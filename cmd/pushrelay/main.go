// Command pushrelay is the push relay: it forwards alerts for the Polythought app, each
// sealed for its phone, to Firebase Cloud Messaging, which only the app's Firebase
// credential may send through. Anyone may run one; the app takes pushes from the relay
// whose Firebase project it was built with.
//
//	pushrelay [serve]   serve instances' registrations and sends
//	pushrelay health    ask the relay listening at PUSHRELAY_ADDR whether it is well, for
//	                    the image's health check
//	pushrelay version
//
// serve reads, from the environment:
//
//	PUSHRELAY_ADDR                       where to listen, :8080 unless set
//	PUSHRELAY_DATA                       the installations' file, /data/pushrelay.db unless set
//	PUSHRELAY_FCM_CREDENTIALS            the JSON key of a service account of the app's Firebase
//	                                     project; or PUSHRELAY_FCM_CREDENTIALS_FILE, a file holding
//	                                     it, else GOOGLE_APPLICATION_CREDENTIALS
//	PUSHRELAY_FCM_PROJECT                the Firebase project, unless the key's
//	PUSHRELAY_SENDS_PER_MINUTE           an installation's sends a minute, 120 unless set
//	PUSHRELAY_SEND_BURST                 and how many at once, 60 unless set
//	PUSHRELAY_REGISTRATIONS_PER_IP       registrations an address may make an hour, an IPv6
//	                                     address by its /64, 10 unless set
//	PUSHRELAY_REGISTRATIONS_PER_NETWORK  registrations an IPv6 /48 may make an hour, 30 unless set
//	PUSHRELAY_REGISTRATIONS_PER_HOUR     registrations of all addresses an hour, none unless set
//	PUSHRELAY_TRUSTED_PROXIES            address ranges of proxies whose X-Forwarded-For is trusted
//	PUSHRELAY_METRICS_TOKEN              the Bearer token /metrics asks for; without one, open,
//	                                     but closed while PUSHRELAY_TRUSTED_PROXIES is set
//	PUSHRELAY_LOG_FORMAT                 text or json, text unless set
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging/slogging"

	"github.com/lein3000zzz/polythought-go/internal/buildinfo"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay/relay"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	var err error

	switch cmd {
	case "serve":
		err = serve(ctx)
	case "health":
		err = health(ctx, or(os.Getenv("PUSHRELAY_ADDR"), ":8080"))
	case "version":
		fmt.Println("pushrelay", buildinfo.Get())
	default:
		err = fmt.Errorf("unknown command %q (want serve, health or version)", cmd)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "pushrelay:", err)
		os.Exit(1)
	}
}

// health asks the relay listening at addr, on this machine, whether it is well: the
// image has no shell or curl for its health check.
func health(ctx context.Context, addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("PUSHRELAY_ADDR: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", port)+pushrelay.PathHealth, nil)
	if err != nil {
		return err
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}

	_ = res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the relay answered %s", res.Status)
	}

	return nil
}

// settings is what serve reads from the environment.
type settings struct {
	addr, data  string
	credentials []byte
	project     string
	server      relay.Config
	jsonLogs    bool
}

func readSettings(getenv func(string) string, readFile func(string) ([]byte, error)) (settings, error) {
	s := settings{
		addr: or(getenv("PUSHRELAY_ADDR"), ":8080"), data: or(getenv("PUSHRELAY_DATA"), "/data/pushrelay.db"),
		project: getenv("PUSHRELAY_FCM_PROJECT"), jsonLogs: getenv("PUSHRELAY_LOG_FORMAT") == "json",
	}

	s.server.MetricsToken = getenv("PUSHRELAY_METRICS_TOKEN")

	var errs []error

	switch file := or(getenv("PUSHRELAY_FCM_CREDENTIALS_FILE"), getenv("GOOGLE_APPLICATION_CREDENTIALS")); {
	case getenv("PUSHRELAY_FCM_CREDENTIALS") != "":
		s.credentials = []byte(getenv("PUSHRELAY_FCM_CREDENTIALS"))
	case file != "":
		b, err := readFile(file)
		if err != nil {
			errs = append(errs, fmt.Errorf("the FCM credential: %w", err))
		}

		s.credentials = b
	default:
		errs = append(errs, errors.New("no FCM credential: set PUSHRELAY_FCM_CREDENTIALS or PUSHRELAY_FCM_CREDENTIALS_FILE"))
	}

	for name, into := range map[string]*int{
		"PUSHRELAY_SENDS_PER_MINUTE": &s.server.SendsPerMinute, "PUSHRELAY_SEND_BURST": &s.server.SendBurst,
		"PUSHRELAY_REGISTRATIONS_PER_IP": &s.server.RegistrationsPerIP, "PUSHRELAY_REGISTRATIONS_PER_NETWORK": &s.server.RegistrationsPerNetwork,
		"PUSHRELAY_REGISTRATIONS_PER_HOUR": &s.server.RegistrationsPerHour,
	} {
		raw := getenv(name)
		if raw == "" {
			continue
		}

		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			errs = append(errs, fmt.Errorf("%s: %q is not a whole number above 0", name, raw))
			continue
		}

		*into = n
	}

	for p := range strings.SplitSeq(getenv("PUSHRELAY_TRUSTED_PROXIES"), ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}

		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("PUSHRELAY_TRUSTED_PROXIES: %q is not a range like 10.0.0.0/8", p))
			continue
		}

		s.server.TrustedProxies = append(s.server.TrustedProxies, prefix.Masked())
	}

	return s, errors.Join(errs...)
}

func or(v, fallback string) string {
	if v != "" {
		return v
	}

	return fallback
}

func serve(ctx context.Context) error {
	s, err := readSettings(os.Getenv, os.ReadFile)
	if err != nil {
		return err
	}

	format := logging.FormatText
	if s.jsonLogs {
		format = logging.FormatJSON
	}

	log, err := slogging.NewSlogLoggerWithConfig(slogging.Config{Level: logging.LevelInfo, Format: format, ToStdout: true})
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	fcm, err := relay.NewFCM(relay.FCMConfig{Credentials: s.credentials, Project: s.project})
	if err != nil {
		return err
	}

	store, err := relay.OpenStore(s.data)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	server := relay.NewServer(store, fcm, s.server, log)
	go server.Run(ctx)

	// Requests get a context of their own, not ctx: a stop lets the sends under way finish,
	// rather than cancel them after FCM may have taken them, so instances send them again.
	srv := &http.Server{
		Addr: s.addr, Handler: server.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}

	stopped := make(chan struct{})

	go func() {
		defer close(stopped)

		<-ctx.Done()

		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		_ = srv.Shutdown(shutdown)
	}()

	log.Info(ctx, "Push relay listening", "addr", srv.Addr, "version", buildinfo.Get().Version)

	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	// The store stays open until the sends under way are done with it.
	<-stopped

	return nil
}
