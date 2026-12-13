package startup

import (
	"context"
	"log"

	"whaleisle/internal/dsh"
	"whaleisle/internal/startuptrace"
	"whaleisle/internal/store/interaction"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	settingsstore "whaleisle/internal/store/settings"
	usagestore "whaleisle/internal/store/usage"
)

// ConnectionAttempt serializes $events projections across reconnect attempts
// for a single Host generation.
type ConnectionAttempt interface {
	WatchNetwork(ctx context.Context) func()
	Begin(ctx context.Context) bool
	WithCurrent(ctx context.Context, fn func()) bool
	Ready(ctx context.Context, hydrate func())
	Retry(ctx context.Context, err error)
	Lost()
	Bootstrap(err error)
}

// DSHRuntimeConfig holds all dependencies required to run a Host generation's
// background event, next-prompt, and interaction-projection loops.
type DSHRuntimeConfig struct {
	Ctx         context.Context
	Generation  uint64
	Tracker     *Tracker
	Plan        *Scheduler
	Client      *dsh.Client
	Mux         *dsh.Mux
	Sessions    *session.Store
	Inter       *interaction.Store
	Schedule    *schedstore.Store
	Settings    *settingsstore.Store
	Usage       *usagestore.Store
	Connection  ConnectionAttempt
	OnRefresh   func()
	OnAnalytics func(bool)

	PluginEvent            func(dsh.EventsEmit)
	OnMarketEventsReady    func(*dsh.Client)
	OnModelCatalogEvent    func(context.Context, *session.Store, string)
	OnProjectEmit          func(*dsh.Client, dsh.EventsEmit)
	OnRefreshProviderOAuth func()
	SyncInteractions       func(*session.Store, *interaction.Store, session.ViewState)
}

// HasPendingInteractions reports whether inter currently has any pending
// approval or question items without exposing Snapshot() to UI build files.
func HasPendingInteractions(inter *interaction.Store) bool {
	return inter != nil && len(inter.Snapshot().Value.Pending) > 0
}

// StartDSHRuntime starts the background connection/events loop, session
// next-prompt loop, and interaction-projection loop for one Host generation.
func StartDSHRuntime(cfg DSHRuntimeConfig) {
	if cfg.Ctx == nil || cfg.Client == nil || cfg.Mux == nil {
		return
	}
	go runDSHLoop(cfg)
	if cfg.Sessions != nil {
		go cfg.Sessions.RunNextPromptLoop(cfg.Ctx)
	}
	if cfg.Sessions != nil && cfg.Inter != nil && cfg.SyncInteractions != nil {
		go runSessionInteractionProjectionLoop(cfg.Ctx, cfg.Sessions, cfg.Inter, cfg.SyncInteractions)
	}
}

func runSessionInteractionProjectionLoop(
	ctx context.Context,
	sessions *session.Store,
	inter *interaction.Store,
	syncFn func(*session.Store, *interaction.Store, session.ViewState),
) {
	if sessions == nil || inter == nil || syncFn == nil {
		return
	}
	for {
		sessChanged := sessions.Changed()
		interChanged := inter.Changed()
		syncFn(sessions, inter, sessions.Published().Value)
		select {
		case <-ctx.Done():
			return
		case <-sessChanged:
		case <-interChanged:
		}
	}
}

func runDSHLoop(cfg DSHRuntimeConfig) {
	ctx := cfg.Ctx
	client := cfg.Client
	mux := cfg.Mux
	inter := cfg.Inter
	sessions := cfg.Sessions
	schedStore := cfg.Schedule
	setStore := cfg.Settings
	usageStore := cfg.Usage
	tracker := cfg.Tracker
	plan := cfg.Plan
	connection := cfg.Connection

	stopNetwork := connection.WatchNetwork(ctx)
	defer stopNetwork()
	startuptrace.Mark("connection.bootstrap_start")
	_ = dsh.MaintainMuxFromBootstrap(ctx, mux, client, func(ctx context.Context) error {
		startuptrace.Mark("connection.carrier_connected")
		if !connection.Begin(ctx) {
			return context.Canceled
		}
		generationDone := make(chan struct{})
		if !mux.BindGeneration(ctx, generationDone) {
			close(generationDone)
			return context.Canceled
		}
		var scheduleEventsOwner *schedstore.EventsOwner
		if schedStore != nil {
			scheduleEventsOwner = schedStore.BeginEvents(ctx, client)
		}
		var eventsOwner *session.EventsOwner
		if sessions != nil {
			eventsOwner = sessions.BeginEvents(ctx, client)
		}
		var delivery *interaction.EventsDeliveryOwner
		if inter != nil {
			delivery = inter.BeginEventsDelivery(ctx, client, mux)
		}
		go func() {
			defer close(generationDone)
			if inter != nil {
				defer inter.RetireEventsDelivery(delivery)
			}
			err := client.FollowEvents(ctx, mux, dsh.EventsFuncs{
				Ready: func(_ dsh.EventsReady) {
					connection.Ready(ctx, func() {
						startuptrace.Mark("connection.events_ready")
						if tracker != nil {
							tracker.Reach(cfg.Generation, EventsReady)
						}
						if cfg.OnMarketEventsReady != nil {
							cfg.OnMarketEventsReady(client)
						}
						if schedStore != nil {
							schedStore.OnEventsReady(scheduleEventsOwner)
						}
						if sessions != nil {
							sessions.InitializeDefaultWorkspace(ctx)
							sessions.OnEventsReady(eventsOwner)
							if plan != nil {
								plan.AfterWorkbench(ctx, cfg.Generation, "speech.catalog", func() { sessions.WatchSpeechCatalogForEvents(eventsOwner) })
								plan.AfterWorkbench(ctx, cfg.Generation, "permission.catalog", func() { sessions.RefreshPermissionCatalogForEvents(eventsOwner) })
							}
						}
					})
				},
				Emit: func(emit dsh.EventsEmit) {
					connection.WithCurrent(ctx, func() {
						if cfg.PluginEvent != nil {
							cfg.PluginEvent(emit)
						}
						if usageStore != nil {
							usageStore.OnAccountNotice(ctx, client, emit)
						}
						if schedStore != nil {
							schedStore.OnEmit(scheduleEventsOwner, emit)
						}
						if setStore != nil {
							setStore.OnEmitMaybeRefresh(ctx, emit)
						}
						if sessions != nil {
							sessions.OnEmit(eventsOwner, emit)
							if cfg.OnModelCatalogEvent != nil {
								cfg.OnModelCatalogEvent(ctx, sessions, emit.Event)
							}
						}
						if cfg.OnProjectEmit != nil {
							cfg.OnProjectEmit(client, emit)
						}
						if (emit.Event == "authorization/settled" || emit.Event == "credentials/record-updated") && cfg.OnRefreshProviderOAuth != nil {
							cfg.OnRefreshProviderOAuth()
						}
					})
				},
				Waterfall: func(wf dsh.EventsWaterfall) (*dsh.EventResultOutcome, error) {
					if inter == nil {
						return nil, nil
					}
					return inter.HandleWaterfallForDelivery(delivery, wf)
				},
				Result: func(result dsh.EventResult, err error) bool {
					if inter != nil {
						return inter.OnResultForDelivery(delivery, result, err)
					}
					return false
				},
				Cancel: func(c dsh.EventsCancel) {
					if inter != nil {
						inter.OnCancelForDelivery(delivery, c)
					}
				},
				Retire: func() {
					if inter != nil {
						inter.RetireEventsDelivery(delivery)
					}
				},
			})
			if ctx.Err() == nil {
				connection.Retry(ctx, err)
			}
		}()
		if sessions != nil {
			sessions.FollowWorkspace(ctx)
			sessions.FollowSelected(ctx)
			sessions.WatchControl(ctx)
			sessions.RefreshProjections(ctx)
		}
		go settingsstore.WatchAnalyticsPolicy(ctx, mux, func(on bool) {
			connection.WithCurrent(ctx, func() {
				if cfg.OnAnalytics != nil {
					cfg.OnAnalytics(on)
				}
				if cfg.OnRefresh != nil {
					cfg.OnRefresh()
				}
			})
		})
		return nil
	}, func(err error) {
		if err != nil {
			log.Print("[connection] lost: ", err)
		}
		if tracker != nil {
			tracker.Lose(cfg.Generation)
		}
		connection.Lost()
	}, func(warning error) {
		log.Print("[connection] ", warning)
	}, func(err error) {
		connection.Bootstrap(err)
	})
}
