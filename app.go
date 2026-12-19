package main

import (
	"HRPMLW/internal/database"
	"HRPMLW/internal/games/rw"
	"HRPMLW/internal/interop"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/services"
	"HRPMLW/internal/session"
	"HRPMLW/internal/snapshot"
	"HRPMLW/internal/updater"
	"context"
	"errors"
	"fmt"
	ipc "github.com/CoreMatch/SamuelClient/desktopipc"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// App struct
//
// ADR-0004: the frontend reaches the backend exclusively through the Wails
// binding methods in bindings.go. There is no frontend-facing HTTP listener;
// the previous embedded Gin server, its routes/middleware, the HTTP client,
// and the SERVER_PORT configuration have all been retired.
//
// The match handoff listener (INTEROP-SPEC.md) is a separate, inter-process
// boundary: a loopback-only HTTP server authenticated by a per-process token
// in a 0600 discovery file. It never serves the frontend and never carries
// credentials.
type App struct {
	desktop    *session.Client
	arena      *ipc.Server
	signingOut atomic.Bool
	pinned     *delivery
	deliveries map[string]*delivery
	warfare    rw.Workspace
	ctx        context.Context

	authService      *services.AuthService
	microsoftService *services.MicrosoftService
	microsoftMu      sync.Mutex
	msDevice         *services.DeviceCodeResponse
	msFlow           string
	bmclService      *services.BMCLAPIService
	launcherService  *services.LauncherService
	javaRepo         *repository.JavaRepository
	tokenStore       services.TokenStore

	// Install cancellation (PENDING-DECISIONS #10): one cancellable context per
	// in-flight download/install, keyed by version id, so CancelInstall can
	// abort it. Guarded by installMu.
	installMu      sync.Mutex
	installCancels map[string]*installCancel

	// In-session download centre (spec 0012 §7 E1.1): one record per network
	// task started since launch, keyed by task id, with taskOrder preserving
	// the order they were started. Nothing here is persisted; a restart clears
	// the list because the transfers died with the process.
	taskMu    sync.Mutex
	tasks     map[string]*downloadTask
	taskOrder []string

	updateMu            sync.Mutex
	updateStatus        UpdateStatus
	updateCandidate     *updater.Update
	updateCheckCancel   context.CancelFunc
	updateInstallCancel context.CancelFunc
	updateCheckID       uint64
	updateInstalling    bool

	// Match handoff state (INTEROP-SPEC §6): single pending slot plus the
	// loopback server publishing it.
	interopServer    *interop.Server
	handoffMu        sync.Mutex
	pendingHandoff   *interop.HandoffPayload
	handoffLaunching bool
	consumedHandoffs map[string]time.Time
	started          bool
	deepLink         *interop.DeepLink

	// Host-owned game lifecycle state: peer snapshots, per-game operations
	// and offline presentation snapshots.
	snapshotStore *snapshot.Store
	snapshotMu    sync.Mutex
	snapshotJSON  string
	opMu          sync.Mutex
	launchOps     map[string]*GameOperation
	launchCancels map[string]context.CancelFunc
	profileMu     sync.Mutex
	sessionEpoch  atomic.Uint64
	accountCtx    context.Context
	accountCancel context.CancelFunc
}

// installCancel pairs a running install's cancel func with an identity the
// cleanup path can compare, so a finished install never deletes a newer
// install registered under the same version id.
type installCancel struct {
	cancel context.CancelFunc
}

// NewApp creates a new App application struct
func NewApp() *App {
	store := &snapshot.Store{Dir: filepath.Join(database.DataDir(), "snapshots")}
	desktop := session.New(database.DataDir())
	desktop.SetRotationHook(func(issuer, subject, oldGeneration, newGeneration string) {
		_ = store.AdoptGeneration(issuer, subject, oldGeneration, newGeneration)
	})
	accountCtx, accountCancel := context.WithCancel(context.Background())
	return &App{
		desktop:          desktop,
		authService:      services.NewAuthService(),
		microsoftService: services.NewMicrosoftService(),
		bmclService:      services.NewBMCLAPIService(),
		launcherService:  services.NewLauncherService(),
		javaRepo:         repository.NewJavaRepository(),
		tokenStore:       services.NewFileTokenStore(filepath.Join(database.DataDir(), "tokens.json")),
		installCancels:   map[string]*installCancel{},
		updateStatus:     UpdateStatus{State: "idle"},
		snapshotStore:    store,
		launchOps:        map[string]*GameOperation{},
		launchCancels:    map[string]context.CancelFunc{},
		accountCtx:       accountCtx,
		accountCancel:    accountCancel,
	}
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if a.accountCtx == nil {
		a.accountCtx, a.accountCancel = context.WithCancel(ctx)
	}

	// Slice F (spec 0012 §8): forward every launch diagnostic to the frontend.
	// The records are sanitized and keyed by launch id, so an exit that arrives
	// out of order still identifies its own process.
	a.launcherService.SetDiagnosticsSink(func(d services.LaunchDiagnostics) {
		a.emit("launcher:diagnostics", d)
	})
	a.launcherService.SetRunHook(a.publishGameSnapshot)
	a.startGameHostLoop(ctx)

	// Initialize database. Data lives next to the executable (ADR-0010);
	// adopt any pre-portability ~/.hrpml data before opening the new path.
	database.AdoptLegacyData(database.DataDir())
	if err := database.Initialize(database.DefaultConfig()); err != nil {
		fmt.Printf("Failed to initialize database: %v\n", err)
	}

	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			_ = a.desktop.RetryRevocations(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	if ipc.Channel == "release" {
		a.startInterop()
	}
	server, err := ipc.Start(arenaHost{a})
	if err != nil {
		fmt.Printf("[arena] local session unavailable: %v\n", err)
	} else {
		a.arena = server
	}

	// A deep link received before startup completed (argv of this process)
	// is acted on now that the listener exists.
	a.handoffMu.Lock()
	link := a.deepLink
	a.handoffMu.Unlock()
	if link != nil {
		a.followDeepLink(link)
	}

	if ipc.Channel == "release" {
		a.startUpdateCheck()
	}
}

// startInterop brings up the loopback handoff listener and publishes the
// discovery file. Every failure is logged and non-fatal: the launcher works
// without the handoff feature.
func (a *App) startInterop() {
	if err := interop.RegisterDeepLinkHandler(); err != nil {
		fmt.Printf("[interop] deep-link registration: %v\n", err)
	}

	srv, err := interop.NewServer(interop.AppReceiver, a.acceptHandoff, func(format string, args ...interface{}) {
		fmt.Printf("[interop] "+format+"\n", args...)
	})
	if err != nil {
		fmt.Printf("[interop] create listener: %v\n", err)
		return
	}
	if err := srv.Start(); err != nil {
		fmt.Printf("[interop] start listener: %v\n", err)
		return
	}
	a.interopServer = srv

	if _, err := interop.WriteDiscovery(interop.AppReceiver, srv.Port(), srv.Token()); err != nil {
		fmt.Printf("[interop] write discovery file: %v\n", err)
	} else {
		fmt.Printf("[interop] handoff listener on 127.0.0.1:%d\n", srv.Port())
	}

	a.handoffMu.Lock()
	a.started = true
	a.handoffMu.Unlock()
}

// shutdown is called when the app is closing
func (a *App) shutdown(ctx context.Context) {
	if a.arena != nil {
		a.arena.Shutdown()
	}
	if a.interopServer != nil {
		a.interopServer.Stop()
	}

	// Close database connection
	if err := database.Close(); err != nil {
		fmt.Printf("Failed to close database: %v\n", err)
	}
}

// HandleDeepLinkArg processes one matchcore:// URL arriving from argv (this
// process or a second instance redirected through the single-instance lock).
// The deep link is an invocation hint only; the real parameters are pulled
// from the sender over the loopback channel (INTEROP-SPEC §7 flow B).
func (a *App) HandleDeepLinkArg(raw string) {
	if raw == "" {
		return
	}
	link, err := interop.ParseDeepLink(raw)
	if err != nil {
		fmt.Printf("[interop] ignoring invalid deep link: %v\n", err)
		return
	}

	a.handoffMu.Lock()
	if !interop.SupportsVersion(link.Version) {
		a.handoffMu.Unlock()
		a.emit("interop:handoff", map[string]interface{}{
			"status":  "version_mismatch",
			"message": fmt.Sprintf("Match handoff protocol version %d is not supported by this SamuelClient (supported: %d). Please update the out-of-date app.", link.Version, interop.ProtocolVersion),
		})
		return
	}
	if a.started {
		a.handoffMu.Unlock()
		a.followDeepLink(link)
		return
	}
	a.deepLink = link
	a.handoffMu.Unlock()
}

// followDeepLink pulls the pending handoff from the sender for up to 30 s
// (the sender may still be publishing its discovery file). Outcomes are
// pushed to the frontend as interop:handoff events; nothing is dropped
// silently.
func (a *App) followDeepLink(link *interop.DeepLink) {
	go func() {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			doc, _ := interop.LoadLiveSenderDiscovery()
			if doc != nil {
				if doc.ProtocolVersion != interop.ProtocolVersion || (link.Version == interop.BedWarsVersion && !doc.BedWarsLaunch) {
					a.emit("interop:handoff", map[string]interface{}{
						"status":  "version_mismatch",
						"message": fmt.Sprintf("The matchmaking client speaks protocol version %d, this SamuelClient speaks %d. Please update the out-of-date app.", doc.ProtocolVersion, interop.ProtocolVersion),
					})
					return
				}
				payload, err := interop.FetchPendingHandoff(doc, link.HandoffID, 3*time.Second)
				if err == nil {
					if verr := payload.Validate(time.Now()); verr != nil || payload.Version != link.Version {
						fmt.Printf("[interop] pulled handoff failed validation: %v\n", verr)
						a.emit("interop:handoff", map[string]interface{}{
							"status":  "invalid",
							"message": "The match handoff from the matchmaking client is malformed and was discarded.",
						})
						return
					}
					fmt.Printf("[interop] handoff pulled from sender: %s match=%s target=%s:%d\n",
						payload.HandoffID, payload.Match.MatchID, payload.Match.JoinTarget.Host, payload.Match.JoinTarget.Port)
					if aerr := a.acceptHandoff(payload); aerr != nil {
						// A push arrived first (slot busy) — that copy wins.
						fmt.Printf("[interop] pull skipped: %v\n", aerr)
					}
					return
				}
				if errors.Is(err, interop.ErrHandoffGone) {
					a.emit("interop:handoff", map[string]interface{}{
						"status":  "gone",
						"message": "The matchmaking client no longer holds this match handoff (already joined or expired).",
					})
					return
				}
				fmt.Printf("[interop] pull attempt failed: %v\n", err)
			}
			time.Sleep(2 * time.Second)
		}
		a.emit("interop:handoff", map[string]interface{}{
			"status":     "pull_timeout",
			"handoff_id": link.HandoffID,
			"message":    "Could not fetch the match details from the matchmaking client. Return to it and retry, or keep this launcher open and try again.",
		})
	}()
}

// acceptHandoff is the interop.Server accept hook: it fills the single
// pending slot and notifies the frontend. The payload carries no credentials
// by protocol design, so it is forwarded to the UI as-is.
func (a *App) acceptHandoff(payload *interop.HandoffPayload) error {
	return a.acceptPinned(payload, nil)
}
func (a *App) acceptPinned(payload *interop.HandoffPayload, pin *delivery) error {
	a.handoffMu.Lock()
	now := time.Now()
	if pin == nil && a.pinned != nil && a.pendingHandoff != nil && a.pinned.expires.After(now) {
		a.handoffMu.Unlock()
		return interop.ErrSlotBusy
	}
	if pin != nil {
		if pin.ctx.Err() != nil {
			a.handoffMu.Unlock()
			return ipc.ErrAssignment
		}
		if a.deliveries == nil {
			a.deliveries = make(map[string]*delivery)
		}
		for id, d := range a.deliveries {
			if !d.expires.After(now) {
				delete(a.deliveries, id)
				continue
			}
			if id == payload.HandoffID {
				a.handoffMu.Unlock()
				if pin.digest == d.digest && pin.ctx == d.ctx {
					return nil
				}
				return ipc.ErrAssignment
			}
			if d.nonce == pin.nonce {
				a.handoffMu.Unlock()
				return ipc.ErrAssignment
			}
		}
		if len(a.deliveries) >= interop.NonceCacheCap {
			a.handoffMu.Unlock()
			return ipc.ErrAssignment
		}
	}
	for id, expires := range a.consumedHandoffs {
		if !expires.After(now) {
			delete(a.consumedHandoffs, id)
		}
	}
	if _, consumed := a.consumedHandoffs[payload.HandoffID]; consumed {
		a.handoffMu.Unlock()
		return nil
	}
	if a.pendingHandoff != nil {
		if payload.Version != interop.BedWarsVersion {
			a.handoffMu.Unlock()
			return interop.ErrSlotBusy
		}
		if a.pendingHandoff.HandoffID == payload.HandoffID {
			a.handoffMu.Unlock()
			return nil
		}
		expires, _ := time.Parse(time.RFC3339, a.pendingHandoff.ExpiresAt)
		if a.handoffLaunching || expires.After(now) && (payload.Version != interop.BedWarsVersion ||
			a.pendingHandoff.Match.GroupID != payload.Match.GroupID ||
			a.pendingHandoff.Match.ProfileUUID != payload.Match.ProfileUUID) {
			a.handoffMu.Unlock()
			return interop.ErrSlotBusy
		}
	}
	a.pendingHandoff = payload
	a.pinned = pin
	if pin != nil {
		a.deliveries[payload.HandoffID] = pin
		context.AfterFunc(pin.ctx, func() { a.dropDelivery(pin) })
		time.AfterFunc(time.Until(pin.expires), func() { a.dropDelivery(pin) })
	}
	a.handoffMu.Unlock()

	a.emit("interop:handoff", map[string]interface{}{
		"status":  "pending",
		"handoff": payload,
	})
	return nil
}
