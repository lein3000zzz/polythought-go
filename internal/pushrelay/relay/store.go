package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

// The relay keeps its installations in one bbolt file: pure Go, one small dependency, a
// single file to back up, and transactions. Each installation is a lookup by ID and a few
// dozen octets; nothing needs SQL, which would bring a far larger dependency.

var bucketInstallations = []byte("installations")

// Installation is an instance registered with the relay, and the key it signs with.
type Installation struct {
	ID        string    `json:"-"`
	Key       []byte    `json:"key"`
	CreatedAt time.Time `json:"createdAt"`
	// UsedAt is about when it last sent, zero until it first does: kept at most once a
	// day, so a send rarely writes.
	UsedAt time.Time `json:"usedAt,omitzero"`
}

// Store keeps installations.
type Store struct {
	db *bolt.DB
}

// OpenStore opens the file at path, made if it is not there, readable by its owner
// alone: it holds the installations' keys.
func OpenStore(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("pushrelay: open %s: %w", path, err)
	}

	err = db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(bucketInstallations)
		return err
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pushrelay: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

// Add keeps a new installation; an ID taken already is an error.
func (s *Store) Add(in Installation) error {
	value, err := json.Marshal(in)
	if err != nil {
		return err
	}

	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketInstallations)
		if b.Get([]byte(in.ID)) != nil {
			return errors.New("pushrelay: the installation ID is taken")
		}

		return b.Put([]byte(in.ID), value)
	})
}

// Get is the installation of id, and whether there is one.
func (s *Store) Get(id string) (Installation, bool, error) {
	var (
		in    Installation
		found bool
	)

	err := s.db.View(func(tx *bolt.Tx) error {
		value := tx.Bucket(bucketInstallations).Get([]byte(id))
		if value == nil {
			return nil
		}

		found = true

		return json.Unmarshal(value, &in)
	})
	if err != nil || !found {
		return Installation{}, false, err
	}

	in.ID = id

	return in, true, nil
}

// Used notes that the installation of id sent at at. One gone since is no error.
func (s *Store) Used(id string, at time.Time) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketInstallations)

		value := b.Get([]byte(id))
		if value == nil {
			return nil
		}

		var in Installation
		if err := json.Unmarshal(value, &in); err != nil {
			return err
		}

		in.UsedAt = at.UTC()

		value, err := json.Marshal(in)
		if err != nil {
			return err
		}

		return b.Put([]byte(id), value)
	})
}

// Expire drops the installations that never sent and were made before unused, and those
// that last sent before idle. It says how many it dropped.
func (s *Store) Expire(unused, idle time.Time) (int, error) {
	var n int

	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketInstallations)

		// Gathered first: deleting under a cursor would skip the key after each one.
		var stale [][]byte

		err := b.ForEach(func(k, v []byte) error {
			var in Installation
			if err := json.Unmarshal(v, &in); err != nil {
				return fmt.Errorf("pushrelay: installation %s: %w", k, err)
			}

			if in.UsedAt.IsZero() && in.CreatedAt.Before(unused) || !in.UsedAt.IsZero() && in.UsedAt.Before(idle) {
				stale = append(stale, append([]byte(nil), k...))
			}

			return nil
		})
		if err != nil {
			return err
		}

		for _, k := range stale {
			if err := b.Delete(k); err != nil {
				return err
			}
		}

		n = len(stale)

		return nil
	})

	return n, err
}

// Count is how many installations there are.
func (s *Store) Count() (int, error) {
	var n int

	err := s.db.View(func(tx *bolt.Tx) error {
		n = tx.Bucket(bucketInstallations).Stats().KeyN
		return nil
	})

	return n, err
}
