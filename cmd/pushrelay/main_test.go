package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func noFiles(name string) ([]byte, error) {
	if name == "/run/secrets/fcm.json" {
		return []byte(`{"from":"file"}`), nil
	}

	return nil, errors.New("no such file")
}

func TestReadSettings(t *testing.T) {
	t.Parallel()

	t.Run("defaults, with the credential given", func(t *testing.T) {
		t.Parallel()

		s, err := readSettings(env(map[string]string{"PUSHRELAY_FCM_CREDENTIALS": `{"k":1}`}), noFiles)
		require.NoError(t, err)
		assert.Equal(t, ":8080", s.addr)
		assert.Equal(t, "/data/pushrelay.db", s.data)
		assert.Equal(t, []byte(`{"k":1}`), s.credentials)
		assert.Zero(t, s.server.SendsPerMinute, "the server's own default")
		assert.False(t, s.jsonLogs)
	})

	t.Run("everything set, the credential from a file", func(t *testing.T) {
		t.Parallel()

		s, err := readSettings(env(map[string]string{
			"PUSHRELAY_ADDR": ":9000", "PUSHRELAY_DATA": "/tmp/r.db", "PUSHRELAY_FCM_CREDENTIALS_FILE": "/run/secrets/fcm.json",
			"PUSHRELAY_FCM_PROJECT": "the-app", "PUSHRELAY_SENDS_PER_MINUTE": "30", "PUSHRELAY_SEND_BURST": "5",
			"PUSHRELAY_REGISTRATIONS_PER_IP": "3", "PUSHRELAY_REGISTRATIONS_PER_NETWORK": "9", "PUSHRELAY_REGISTRATIONS_PER_HOUR": "100",
			"PUSHRELAY_TRUSTED_PROXIES": "10.0.0.0/8, 172.16.0.1/12", "PUSHRELAY_METRICS_TOKEN": "m", "PUSHRELAY_LOG_FORMAT": "json",
		}), noFiles)
		require.NoError(t, err)
		assert.Equal(t, []byte(`{"from":"file"}`), s.credentials)
		assert.Equal(t, "the-app", s.project)
		assert.Equal(t, 30, s.server.SendsPerMinute)
		assert.Equal(t, 5, s.server.SendBurst)
		assert.Equal(t, 3, s.server.RegistrationsPerIP)
		assert.Equal(t, 9, s.server.RegistrationsPerNetwork)
		assert.Equal(t, 100, s.server.RegistrationsPerHour)
		assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12")}, s.server.TrustedProxies)
		assert.Equal(t, "m", s.server.MetricsToken)
		assert.True(t, s.jsonLogs)
	})

	t.Run("says every problem at once", func(t *testing.T) {
		t.Parallel()

		_, err := readSettings(env(map[string]string{"PUSHRELAY_SEND_BURST": "0", "PUSHRELAY_TRUSTED_PROXIES": "10.0.0.1"}), noFiles)
		require.Error(t, err)
		assert.ErrorContains(t, err, "no FCM credential")
		assert.ErrorContains(t, err, "PUSHRELAY_SEND_BURST")
		assert.ErrorContains(t, err, "PUSHRELAY_TRUSTED_PROXIES")

		_, err = readSettings(env(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": "/nowhere.json"}), noFiles)
		assert.ErrorContains(t, err, "the FCM credential: no such file")
	})
}

func TestHealth(t *testing.T) {
	t.Parallel()

	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/healthz", r.URL.Path)
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)

	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	require.NoError(t, err)

	require.NoError(t, health(context.Background(), ":"+port))

	status = http.StatusServiceUnavailable
	require.ErrorContains(t, health(context.Background(), ":"+port), "503")

	require.Error(t, health(context.Background(), "no port"))
}
