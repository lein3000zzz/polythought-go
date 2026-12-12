package ports

import (
	"context"
	"encoding/json"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// DatasetStageID is a replace in progress: rows staged, to be swapped in at once.
type DatasetStageID string

// NewRow is a row to store: its key, when the dataset has a key field, and its JSON.
type NewRow struct {
	Key string
	At  time.Time
	Row []byte
}

// DatasetRepository keeps users' datasets and their rows.
type DatasetRepository interface {
	Create(ctx context.Context, d domain.Dataset) error
	// List is the owner's datasets, by name, with their rows and bytes counted.
	List(ctx context.Context, owner domain.UserID) ([]domain.Dataset, error)
	// Get is the owner's dataset by name, counted; domain.ErrNotFound for none.
	Get(ctx context.Context, owner domain.UserID, name string) (domain.Dataset, error)
	SetKeep(ctx context.Context, id domain.DatasetID, days, rows int, at time.Time) error
	Delete(ctx context.Context, id domain.DatasetID) error

	// Rows are a page of rows after seq, ascending; Newest, the last n appended, ascending
	// too; Latest, the row with the key last appended, domain.ErrNotFound for none.
	Rows(ctx context.Context, id domain.DatasetID, after int64, limit int) ([]domain.DatasetRow, error)
	Newest(ctx context.Context, id domain.DatasetID, n int) ([]domain.DatasetRow, error)
	Latest(ctx context.Context, id domain.DatasetID, key string) (domain.DatasetRow, error)
	// NewestBefore and LatestBefore read as Newest and Latest do, of the rows recorded
	// before then alone: for a backtest, as the dataset was at its time.
	NewestBefore(ctx context.Context, id domain.DatasetID, n int, before time.Time) ([]domain.DatasetRow, error)
	LatestBefore(ctx context.Context, id domain.DatasetID, key string, before time.Time) (domain.DatasetRow, error)

	// Append adds rows, then drops the oldest past keep, when keep is above zero.
	Append(ctx context.Context, id domain.DatasetID, rows []NewRow, keep int, at time.Time) error

	// Stage starts a replace; StageRows adds to it; StageSize counts it; Swap makes its rows
	// the dataset's at once, the old ones gone; Unstage drops it.
	Stage(ctx context.Context, id domain.DatasetID, at time.Time) (DatasetStageID, error)
	StageRows(ctx context.Context, id domain.DatasetID, stage DatasetStageID, rows []NewRow) error
	StageSize(ctx context.Context, id domain.DatasetID, stage DatasetStageID) (rows int, bytes int64, err error)
	Swap(ctx context.Context, id domain.DatasetID, stage DatasetStageID, at time.Time) error
	Unstage(ctx context.Context, id domain.DatasetID, stage DatasetStageID) error

	// Bytes is what the owner's datasets take, stages included.
	Bytes(ctx context.Context, owner domain.UserID) (int64, error)
	// BytesByOwner is what each user's take, for admins.
	BytesByOwner(ctx context.Context) (map[domain.UserID]int64, error)

	// Sweep drops rows older than their dataset keeps and stages started before staleStage,
	// saying how many rows went.
	Sweep(ctx context.Context, now, staleStage time.Time) (int64, error)
}

// DatasetStore is what the dataset nodes need: the owner's dataset by name, refused with
// domain.ErrDataOff when an admin keeps datasets from them, rows recorded into it, and rows
// read from it.
type DatasetStore interface {
	Get(ctx context.Context, owner domain.UserID, name string) (domain.Dataset, error)
	// Record appends rows, each checked alone: those the dataset refuses come back by their
	// index, the rest go in together. An error refuses them all.
	Record(ctx context.Context, d domain.Dataset, rows []json.RawMessage) (refused map[int]error, err error)
	// Latest is the row last appended with the key, domain.ErrNotFound for none; Newest,
	// the last n appended, oldest first.
	Latest(ctx context.Context, d domain.Dataset, key string) (domain.DatasetRow, error)
	Newest(ctx context.Context, d domain.Dataset, n int) ([]domain.DatasetRow, error)
}
