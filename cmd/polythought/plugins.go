package main

import (
	"cmp"
	"context"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/adapters/plugindir"
	"github.com/lein3000zzz/polythought-go/internal/adapters/pluginhost"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/config"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/plugins"
	"github.com/lein3000zzz/polythought-go/internal/core/services/settings"
)

// initPlugins loads the plugins admins installed and approved (5c), as the server starts
// (D317): kept in the plugins directory (D315), served the host API from the app's
// services (5b), supervised (D320), each under the sandbox (5d), or not started where there
// is none (D338). Their nodes join the registry before anything reads it. Who may use each
// applies at once; the rest at the next start.
func (a *app) initPlugins(ctx context.Context, pmc polymarket, allowPrivate func() bool, proxy func() string) error {
	dir, err := plugindir.Open(a.settings.Current().String(config.KeyPluginsDir))
	if err != nil {
		return err
	}

	if a.noSandbox != nil {
		a.util.Logger.Warn(ctx, "Plugins cannot be sandboxed here: they start only where admins allow unsandboxed plugins", logging.Err(a.noSandbox))
	}

	files := plugindir.NewFiles(dir, func() []string { return a.settings.Current().Strings(config.KeyPluginTrustedKeys) })
	repo := postgres.NewPlugins(a.db)

	a.pluginRuntime = pluginhost.NewRuntime(ctx, pluginhost.Deps{
		Util:         a.util,
		Credentials:  a.credentials,
		Store:        a.sandboxed.store,
		AllowPrivate: allowPrivate,
		Proxy:        proxy,
		Limits:       func() pluginhost.Limits { return pluginLimits(a.settings.Current()) },
		Settings:     func(id string) map[string]any { return a.plugins.RunSettings(id) },
		Sandbox:      a.launcher,
		NoSandbox:    a.noSandbox,
		Unsandboxed:  func() bool { return a.settings.Current().Bool(config.KeyPluginUnsandboxed) },
		Caps:         func(id string) pluginhost.Caps { return pluginCaps(a.settings.Current(), a.plugins.CapsOf(id)) },
		Data: pluginhost.Data{
			Events: a.reads.events, Books: a.reads.books, History: a.reads.history, Trades: a.reads.trades,
			Positions: a.reads.positions,
			Wallets:   postgres.NewWallets(a.db),
		},
		// A test run's plugin nodes keep what they would send, store or trade to the run.
		Telegram: pluginhost.Telegram{Messenger: a.sandboxed.messenger, Asker: a.sandboxed.asker, Reminder: a.sandboxed.reminder},
		Trading:  pluginhost.Trading{Orders: a.sandboxed.trading, Batches: a.sandboxed.trading, Canceller: a.sandboxed.trading},
	}, a.registry, pluginhost.WithChecks(func(id, version string) error {
		return a.plugins.CheckFiles(ctx, id, version) // held to what was installed and approved (P16)
	}, a.notify.PluginCrashed))

	a.util.OnShutdown(func(context.Context) error {
		a.pluginRuntime.Close()
		return nil
	})

	a.plugins = plugins.New(repo, files, a.pluginRuntime, laterPauser{a}, a.util.Logger,
		plugins.WithSettings(repo, a.box),
		plugins.WithFetcher(plugindir.NewFetcher(allowPrivate, proxy, nil)),
		plugins.WithNotifier(a.notify),
		plugins.WithLimits(func() plugins.Limits {
			return plugins.Limits{MaxArchive: int64(a.settings.Current().Int(config.KeyPluginMaxArchive)) << 20}
		}))

	return a.plugins.Load(ctx)
}

// pluginLimits are what one run of a plugin may ask of the host (D293).
func pluginLimits(s *settings.Snapshot) pluginhost.Limits {
	return pluginhost.Limits{
		HostCalls:  s.Int(config.KeyCodeHostCalls),
		FetchTime:  s.Duration(config.KeyPluginFetchTime),
		FetchBody:  s.Int(config.KeyPluginFetchBody) << 10,
		StoreBytes: s.Int(config.KeyPluginStoreSize) << 10,
	}
}

// pluginCaps are what one plugin may take (D341, D343): its own caps, set on its card, or
// the Config page's (D346).
func pluginCaps(s *settings.Snapshot, own domain.PluginCaps) pluginhost.Caps {
	return pluginhost.Caps{
		Data:   int64(cmp.Or(own.DataMiB, s.Int(config.KeyPluginDataCap))) << 20,
		Memory: int64(cmp.Or(own.MemoryMiB, s.Int(config.KeyPluginMemoryCap))) << 20,
	}
}

// laterPauser pauses through the workflows service, made after the plugins load.
type laterPauser struct{ a *app }

func (l laterPauser) Pause(ctx context.Context, why func(domain.Workflow) string) (int, error) {
	return l.a.workflows.Pause(ctx, why)
}

// CheckPluginAccess refuses nodes of plugins a workflow's owner may not use (D282).
func (c workflowChecks) CheckPluginAccess(ctx context.Context, w domain.Workflow) error {
	reg, err := c.types.For(ctx, w.OwnerID)
	if err != nil {
		return err
	}

	return reg.CheckPluginAccess(ctx, w, c.plugins)
}
