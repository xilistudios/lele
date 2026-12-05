package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/cron"
	"github.com/xilistudios/lele/pkg/devices"
	"github.com/xilistudios/lele/pkg/durable"
	"github.com/xilistudios/lele/pkg/heartbeat"
	"github.com/xilistudios/lele/pkg/lockfile"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/server"
	"github.com/xilistudios/lele/pkg/state"
	"github.com/xilistudios/lele/pkg/store"
	"github.com/xilistudios/lele/pkg/tools"
	"github.com/xilistudios/lele/pkg/update"
	"github.com/xilistudios/lele/pkg/voice"
)

var gatewayOut io.Writer = os.Stdout

func parseGatewayFlags(args []string) (desktop bool, port int, debug bool) {
	port = -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--desktop":
			desktop = true
		case "--port":
			if i+1 < len(args) {
				if n, err := strconv.Atoi(args[i+1]); err == nil {
					port = n
				}
				i++
			}
		case "--debug", "-d":
			debug = true
		}
	}
	if os.Getenv("LELE_DESKTOP") == "1" {
		desktop = true
	}
	return desktop, port, debug
}

type gatewayBindWarning struct {
	component string
	message   string
	fields    map[string]interface{}
}

func configFilePresent(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func gatewayBindWarnings(cfg *config.Config, serverHost string, serverPort int, desktop, configFileExists bool) []gatewayBindWarning {
	if desktop || cfg == nil {
		return nil
	}

	warnings := make([]gatewayBindWarning, 0, 2)

	if cfg.Channels.Native.Enabled && !channels.IsLoopbackHost(serverHost) {
		rateLimitState := "disabled"
		if cfg.Channels.Native.RateLimit.Enabled {
			rateLimitState = "enabled"
		}
		warnings = append(warnings, gatewayBindWarning{
			component: "native",
			message: fmt.Sprintf("native API binds %s:%d (reachable from the network) with rate limiting %s — anyone who pairs can run tools; set gateway.host or server.host to 127.0.0.1 unless LAN access is intended",
				serverHost, serverPort, rateLimitState),
			fields: map[string]interface{}{"host": serverHost, "port": serverPort, "rate_limit_enabled": cfg.Channels.Native.RateLimit.Enabled},
		})
	}

	if configFileExists && !cfg.HostExplicitlyConfigured() && channels.IsLoopbackHost(serverHost) {
		warnings = append(warnings, gatewayBindWarning{
			component: "server",
			message: fmt.Sprintf("gateway.host is unset; lele binds loopback (%s) by default. "+
				"Set gateway.host explicitly (e.g. \"0.0.0.0\") for LAN access.", config.DefaultGatewayHost),
			fields: map[string]interface{}{"host": serverHost, "port": serverPort, "default": config.DefaultGatewayHost},
		})
	}

	return warnings
}

func shouldServeWebUI(cfg *config.Config, desktop bool) bool {
	if desktop {
		return true
	}
	if cfg == nil {
		return true
	}
	return cfg.Channels.Web.Enabled
}

func emitDesktopError(code string, extra map[string]interface{}) {
	payload := make(map[string]interface{}, len(extra)+1)
	for k, v := range extra {
		payload[k] = v
	}
	payload["code"] = code
	data, err := json.Marshal(payload)
	if err != nil {
		fmt.Fprintf(os.Stdout, "LELE_ERROR {\"code\":%q}\n", code)
		return
	}
	fmt.Fprintf(os.Stdout, "LELE_ERROR %s\n", data)
}

func gatewayCmd() {
	desktop, portOverride, debug := parseGatewayFlags(os.Args[2:])
	if debug {
		logger.SetLevel(logger.DEBUG)
		fmt.Fprintln(gatewayOut, "🔍 Debug mode enabled")
	}
	if desktop {
		gatewayOut = os.Stderr
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(gatewayOut, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	if desktop {
		cfg.Channels.Native.Enabled = true
	}

	setupFileLogging(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var instanceLock *lockfile.Lock
	if desktop {
		lockPath := filepath.Join(getLeleDir(), "gateway.lock")
		lock, err := acquireInstanceLock(lockPath)
		if err != nil {
			var arErr *lockfile.AlreadyRunningError
			if errors.As(err, &arErr) {
				emitDesktopError("already_running", map[string]interface{}{"pid": arErr.PID})
				os.Exit(1)
			}
			emitDesktopError("lock_failed", map[string]interface{}{"error": err.Error()})
			os.Exit(1)
		}
		instanceLock = lock
	}

	coord := update.NewShutdownCoordinator(update.DefaultShutdownBudget)

	msgBus := bus.NewMessageBus()

	dbPath := defaultDBPath()
	s, storeCleanup, storeErr := openSharedStore(dbPath, "gateway")
	if storeErr != nil {
		logger.WarnC("store", fmt.Sprintf("Failed to open SQLite store at %s: %v — falling back to JSON storage", dbPath, storeErr))
	}
	if s == nil {
		defer storeCleanup()
	}
	agentLoop := agent.NewAgentLoopWithStore(cfg, msgBus, s)

	fmt.Fprintln(gatewayOut, "\n📦 Agent Status:")
	startupInfo := agentLoop.GetStartupInfo()
	toolsInfo, _ := startupInfo["tools"].(map[string]interface{})
	skillsInfo, _ := startupInfo["skills"].(map[string]interface{})
	if toolsInfo == nil {
		toolsInfo = map[string]interface{}{"count": 0}
	}
	if skillsInfo == nil {
		skillsInfo = map[string]interface{}{"available": 0, "total": 0}
	}
	fmt.Fprintf(gatewayOut, "  • Tools: %d loaded\n", toolsInfo["count"])
	fmt.Fprintf(gatewayOut, "  • Skills: %d/%d available\n",
		skillsInfo["available"],
		skillsInfo["total"])

	approvalManager := channels.NewApprovalManager()
	agentLoop.SetApprovalManager(approvalManager)

	execTimeout := time.Duration(cfg.Tools.Cron.ExecTimeoutMinutes) * time.Minute
	cronService := setupCronTool(agentLoop.GetProvidable(), agentLoop, msgBus, cfg.WorkspacePath(), cfg.Agents.Defaults.RestrictToWorkspace, execTimeout, cfg)

	if s := agentLoop.Store(); s != nil {
		if err := cronService.SetStore(s.Cron()); err != nil {
			logger.WarnCF("gateway", "Cron store unavailable; keeping the in-memory jobs", map[string]interface{}{"error": err.Error()})
		}
	}

	heartbeatService := heartbeat.NewHeartbeatService(
		cfg.WorkspacePath(),
		cfg.Heartbeat.Interval,
		cfg.Heartbeat.Enabled,
	)
	heartbeatService.SetBus(msgBus)
	heartbeatService.SetHandler(func(prompt, channel, chatID string) *tools.ToolResult {
		if channel == "" || chatID == "" {
			channel, chatID = "cli", "direct"
		}
		response, err := agentLoop.GetProvidable().ProcessHeartbeat(context.Background(), prompt, channel, chatID)
		if err != nil {
			return tools.ErrorResult(fmt.Sprintf("Heartbeat error: %v", err))
		}
		if response == "HEARTBEAT_OK" {
			return tools.SilentResult("Heartbeat OK")
		}
		return tools.SilentResult(response)
	})

	channelManager, err := channels.NewManager(cfg, msgBus, channelProvidable(agentLoop), approvalManager)
	if err != nil {
		fmt.Fprintf(gatewayOut, "Error creating channel manager: %v\n", err)
		os.Exit(1)
	}

	agentLoop.SetChannelManager(channelManager)

	if s := agentLoop.Store(); s != nil {
		channelManager.SetTelegramKVRepo(s.KV())
		channelManager.SetNativeClientStore(s.NativeClients())
	} else if storeErr != nil && !errors.Is(storeErr, store.ErrUnsupportedPlatform) {
		channelManager.SetNativeStoreUnavailable(storeErr)
	}

	var spoolRepo *store.SpoolRepo
	if s := agentLoop.Store(); s != nil {
		spoolRepo = s.Spool()
	}
	di := setupDurableInbound(cfg.Session.DurableInboundEnabled(), spoolRepo, msgBus, agentLoop, channelManager)

	deliver := func(ctx context.Context, msg bus.OutboundMessage) durable.Delivery {
		return deliveryFor(channelManager.SendToPeer(ctx, msg.Channel, msg))
	}
	do := setupDurableOutbound(cfg.Session.DurableOutboundEnabled(), spoolRepo, msgBus, channelManager, deliver)

	var transcriber *voice.GroqTranscriber
	if cfg.Providers.Groq.APIKey != "" {
		transcriber = voice.NewGroqTranscriber(cfg.Providers.Groq.APIKey, cfg.Providers.Groq.APIBase)
	}

	if transcriber != nil {
		channelManager.SetTranscriber(transcriber)
	}

	enabledChannels := channelManager.GetEnabledChannels()
	if len(enabledChannels) > 0 {
		fmt.Fprintf(gatewayOut, "✓ Channels enabled: %s\n", enabledChannels)
	} else {
		fmt.Fprintln(gatewayOut, "⚠ Warning: No channels enabled")
	}

	serverHost := cfg.EffectiveServerHost()
	serverPort := cfg.EffectiveServerPort()

	if desktop {
		serverHost = "127.0.0.1"
		if portOverride >= 0 {
			serverPort = portOverride
		} else {
			serverPort = 0
		}
	} else if portOverride >= 0 {
		serverPort = portOverride
	}

	for _, warning := range gatewayBindWarnings(cfg, serverHost, serverPort, desktop, configFilePresent(getConfigPath())) {
		logger.WarnCF(warning.component, warning.message, warning.fields)
	}

	srv := server.New(&server.Config{
		Host: serverHost,
		Port: serverPort,
	})

	srv.RegisterHealth()

	if shouldServeWebUI(cfg, desktop) {
		distFS, err := fs.Sub(embeddedFiles, "web/dist")
		if err != nil {
			logger.WarnC("server", "Web UI assets not available (build frontend with 'make build')")
		} else {
			srv.RegisterWebUI(http.FS(distFS))
		}

		if _, ok := channelManager.GetChannel("native"); !ok {
			logger.WarnC("server", "Web UI is enabled (channels.web.enabled=true) but the native channel is disabled; the SPA would have no API/WebSocket backend. Enable channels.native or set channels.web.enabled=false")
		}
	} else {
		logger.InfoCF("server", "Web UI disabled by config (channels.web.enabled=false); serving API only", nil)
	}

	if nativeCh, ok := channelManager.GetChannel("native"); ok {
		if nc, ok := nativeCh.(*channels.NativeChannel); ok {
			nc.RegisterRoutes(srv.Mux())
			nc.SetCronService(cronService)
			if ks := agentLoop.KeyringService(); ks != nil {
				nc.SetKeyringService(ks)
			}
			channels.SetBuildInfo(version, gitCommit, buildTime)
			updateBackupDir := filepath.Join(getLeleDir(), "backups")
			updater := update.NewUpdater(cfg.Updates.Repo, updateBackupDir, version)
			nc.SetUpdateService(updater)
			if updater.Restarter != nil {
				updater.Restarter.OnRestart = func(string) {
					runGracefulShutdown(coord, agentLoop, cancel)
				}
			}
			nc.SetReloadConfig(func() error {
				updated, err := config.LoadConfig(getConfigPath())
				if err != nil {
					return fmt.Errorf("failed to load config: %w", err)
				}
				agentLoop.ReloadRegistry(updated)
				if err := channelManager.ReloadConfig(updated); err != nil {
					return fmt.Errorf("failed to reload channels: %w", err)
				}
				heartbeatService.UpdateConfig(updated.Heartbeat.Interval, updated.Heartbeat.Enabled)
				return nil
			})
			nc.SetReloadMCP(agentLoop.SyncMCPServers)
			if desktop {
				token := os.Getenv("LELE_DESKTOP_TOKEN")
				if token != "" {
					refresh := os.Getenv("LELE_DESKTOP_REFRESH")
					if refresh == "" {
						sum := sha256.Sum256([]byte(token + ":refresh"))
						refresh = hex.EncodeToString(sum[:])
					}
					if err := nc.RegisterDesktopClient(token, refresh); err != nil {
						logger.ErrorCF("native", "Failed to register desktop client", map[string]interface{}{"error": err.Error()})
					} else {
						logger.InfoCF("native", "Desktop client registered", map[string]interface{}{"client_id": channels.DesktopClientID})
					}
				} else {
					logger.WarnC("native", "Desktop mode enabled but LELE_DESKTOP_TOKEN not set; desktop auto-auth disabled")
				}
			}
		}
	}

	if lineCh, ok := channelManager.GetChannel("line"); ok {
		if lc, ok := lineCh.(*channels.LINEChannel); ok {
			lc.RegisterWebhook(srv.Mux())
		}
	}

	ln, err := listenGateway(serverHost, serverPort, os.Getenv(update.RestartChildEnvKey) == "1")
	if err != nil {
		if desktop {
			emitDesktopError("bind_failed", map[string]interface{}{"error": err.Error()})
			os.Exit(1)
		}
		fmt.Fprintf(gatewayOut, "Error binding server: %v\n", err)
		os.Exit(1)
	}
	actualAddr := ln.Addr().String()

	fmt.Fprintf(gatewayOut, "✓ Unified server starting on %s\n", actualAddr)
	if shouldServeWebUI(cfg, desktop) {
		fmt.Fprintln(gatewayOut, "  • Web UI:      /")
	} else {
		fmt.Fprintln(gatewayOut, "  • Web UI:      disabled (channels.web.enabled=false)")
	}
	fmt.Fprintln(gatewayOut, "  • API:         /api/v1/*")
	fmt.Fprintln(gatewayOut, "  • Health:      /health, /ready")
	fmt.Fprintln(gatewayOut, "  • WebSocket:   /api/v1/ws")
	if lineCh, ok := channelManager.GetChannel("line"); ok {
		_ = lineCh
		fmt.Fprintln(gatewayOut, "  • LINE webhook /webhook/line")
	}
	fmt.Fprintln(gatewayOut, "Press Ctrl+C to stop")

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.ErrorCF("server", "Unified server error", map[string]interface{}{"error": err.Error()})
		}
	}()
	if desktop {
		_, portStr, _ := net.SplitHostPort(actualAddr)
		port, _ := strconv.Atoi(portStr)
		fmt.Fprintf(os.Stdout, "LELE_READY {\"url\":\"http://%s\",\"port\":%d}\n", actualAddr, port)
	}

	if err := cronService.Start(); err != nil {
		fmt.Fprintf(gatewayOut, "Error starting cron service: %v\n", err)
	}
	fmt.Fprintln(gatewayOut, "✓ Cron service started")

	if err := heartbeatService.Start(); err != nil {
		fmt.Fprintf(gatewayOut, "Error starting heartbeat service: %v\n", err)
	}
	fmt.Fprintln(gatewayOut, "✓ Heartbeat service started")

	stateManager := state.NewManager(cfg.WorkspacePath())
	deviceService := devices.NewService(devices.Config{
		Enabled:    cfg.Devices.Enabled,
		MonitorUSB: cfg.Devices.MonitorUSB,
	}, stateManager)
	deviceService.SetBus(msgBus)
	if err := deviceService.Start(ctx); err != nil {
		fmt.Fprintf(gatewayOut, "Error starting device service: %v\n", err)
	} else if cfg.Devices.Enabled {
		fmt.Fprintln(gatewayOut, "✓ Device event service started")
	}

	di.Drain(ctx)

	if err := channelManager.StartAll(ctx); err != nil {
		fmt.Fprintf(gatewayOut, "Error starting channels: %v\n", err)
	}

	do.Drain(ctx)

	reload := runtimeConfigReload{
		channels: channelManager.ReloadConfig,
		agents:   agentLoop.ReloadRegistry,
		heartbeat: func(updated *config.Config) {
			heartbeatService.UpdateConfig(updated.Heartbeat.Interval, updated.Heartbeat.Enabled)
		},
		devices: func(updated *config.Config) {
			deviceService.UpdateConfig(devices.Config{Enabled: updated.Devices.Enabled, MonitorUSB: updated.Devices.MonitorUSB})
		},
	}
	configWatcher := config.NewConfigWatcher(getConfigPath())
	configWatcher.OnReloadError = func(err error) {
		logger.WarnCF("config", "Config reload failed; keeping the previous settings", map[string]interface{}{"error": err.Error()})
	}
	go func() {
		if err := configWatcher.Start(ctx, reload.apply); err != nil {
			logger.ErrorCF("config", "Config watcher error", map[string]interface{}{"error": err.Error()})
		}
	}()

	go agentLoop.Run(ctx)

	di.StartPump(ctx)

	do.StartPump(ctx)

	if desktop && instanceLock != nil {
		lock := instanceLock
		coord.RegisterCritical("lock-release", 2*time.Second, func(context.Context) error {
			return lock.Release()
		})
	}
	coord.RegisterCritical("mcp-stop", 5*time.Second, func(context.Context) error {
		return agentLoop.CloseMCPManagers()
	})
	coord.Register("services-stop", 5*time.Second, func(context.Context) error {
		deviceService.Stop()
		heartbeatService.Stop()
		cronService.Stop()
		configWatcher.Stop()
		return nil
	})
	coord.Register("http-stop", 5*time.Second, func(hookCtx context.Context) error {
		return srv.Stop(hookCtx)
	})
	coord.Register("channels-stop", 5*time.Second, func(hookCtx context.Context) error {
		return channelManager.StopAll(hookCtx)
	})
	coord.Register("sessions-save", 5*time.Second, func(context.Context) error {
		if sm := agentLoop.SessionManager(); sm != nil {
			saved, failed := sm.SaveAll()
			logger.InfoCF("gateway", "Sessions flushed at shutdown", map[string]interface{}{
				"saved":  saved,
				"failed": failed,
			})
		}
		return nil
	})
	coord.Register("durable-inbound-shutdown", 3*time.Second, func(context.Context) error {
		return di.Shutdown()
	})
	coord.Register("durable-outbound-shutdown", 3*time.Second, func(context.Context) error {
		return do.Shutdown()
	})
	coord.Register("agent-drain", 10*time.Second, func(hookCtx context.Context) error {
		return agentLoop.Shutdown(hookCtx)
	})

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	<-sigChan

	fmt.Fprintln(gatewayOut, "\nShutting down...")
	runGracefulShutdown(coord, agentLoop, cancel)
	fmt.Fprintln(gatewayOut, "✓ Gateway stopped")
}

type durableInbound struct {
	inbound *durable.Inbound

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func setupDurableInbound(
	enabled bool,
	spool *store.SpoolRepo,
	msgBus *bus.MessageBus,
	agentLoop *agent.AgentLoop,
	channelManager *channels.Manager,
) *durableInbound {
	if !enabled || spool == nil || msgBus == nil {
		return nil
	}

	d := durable.NewInbound(spool, msgBus.PublishInbound)
	if agentLoop != nil {
		agentLoop.SetInboundDurability(d)
	}
	if channelManager != nil {
		channelManager.SetInboundSpooler(d)
	}

	logger.InfoCF("durable", "Durable inbound enabled", map[string]interface{}{
		"instance": d.InstanceID(),
	})
	return &durableInbound{inbound: d}
}

func (di *durableInbound) Drain(ctx context.Context) {
	if di == nil {
		return
	}
	if _, err := di.inbound.Drain(ctx); err != nil {
		logger.WarnCF("durable", "Durable inbound drain reported an error; the pump will retry",
			map[string]interface{}{"error": err.Error()})
	}
}

func (di *durableInbound) StartPump(ctx context.Context) {
	if di == nil {
		return
	}

	di.mu.Lock()
	if di.done != nil {
		di.mu.Unlock()
		logger.WarnC("durable", "Durable inbound pump already started; ignoring duplicate start")
		return
	}
	pumpCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	di.cancel = cancel
	di.done = done
	di.mu.Unlock()

	go func() {
		defer close(done)
		di.inbound.StartPump(pumpCtx)
	}()
}

func (di *durableInbound) Shutdown() error {
	if di == nil {
		return nil
	}

	di.mu.Lock()
	cancel, done := di.cancel, di.done
	di.cancel, di.done = nil, nil
	di.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	released, err := di.inbound.ReleaseClaims()
	if err != nil {
		logger.WarnCF("durable", "Releasing inbound claims at shutdown failed",
			map[string]interface{}{"count": released, "error": err.Error()})
		return err
	}
	logger.InfoCF("durable", "Released inbound claims at shutdown",
		map[string]interface{}{"count": released})
	return nil
}

type durableOutbound struct {
	outbound *durable.Outbound

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func deliveryFor(outcome channels.SendOutcome) durable.Delivery {
	delivery := durable.Delivery{
		Delivered:    outcome.Delivered,
		SentAnyChunk: outcome.SentAnyChunk,
		Err:          outcome.Err,
	}
	var rateLimited *channels.RateLimitError
	if errors.As(outcome.Err, &rateLimited) {
		delivery.RetryAfter = rateLimited.RetryAfter
	}
	return delivery
}

func setupDurableOutbound(
	enabled bool,
	spool *store.SpoolRepo,
	msgBus *bus.MessageBus,
	channelManager *channels.Manager,
	deliver durable.DeliverFunc,
) *durableOutbound {
	if !enabled {
		return nil
	}

	if spool == nil {
		logger.WarnCF("gateway", "Durable outbound requested but spool unavailable",
			map[string]interface{}{"reason": "no SQLite store configured; outbound stays non-durable"})
		return nil
	}
	if msgBus == nil || channelManager == nil || deliver == nil {
		return nil
	}

	d := durable.NewOutbound(spool, deliver)
	msgBus.SetOutboundSpooler(d)
	channelManager.SetOutboundSpooler(d, d)

	logger.InfoCF("durable", "Durable outbound enabled", map[string]interface{}{
		"instance": d.InstanceID(),
	})
	return &durableOutbound{outbound: d}
}

func (do *durableOutbound) Drain(ctx context.Context) {
	if do == nil {
		return
	}
	if _, err := do.outbound.Drain(ctx); err != nil {
		logger.WarnCF("durable", "Durable outbound drain reported an error; the pump will retry",
			map[string]interface{}{"error": err.Error()})
	}
}

func (do *durableOutbound) StartPump(ctx context.Context) {
	if do == nil {
		return
	}

	do.mu.Lock()
	if do.done != nil {
		do.mu.Unlock()
		logger.WarnC("durable", "Durable outbound pump already started; ignoring duplicate start")
		return
	}
	pumpCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	do.cancel = cancel
	do.done = done
	do.mu.Unlock()

	go func() {
		defer close(done)
		do.outbound.StartPump(pumpCtx)
	}()
}

func (do *durableOutbound) Shutdown() error {
	if do == nil {
		return nil
	}

	do.mu.Lock()
	cancel, done := do.cancel, do.done
	do.cancel, do.done = nil, nil
	do.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	released, err := do.outbound.ReleaseClaims()
	if err != nil {
		logger.WarnCF("durable", "Releasing outbound claims at shutdown failed",
			map[string]interface{}{"count": released, "error": err.Error()})
		return err
	}
	logger.InfoCF("durable", "Released outbound claims at shutdown",
		map[string]interface{}{"count": released})
	return nil
}

var teardownOnce sync.Map

func teardownGuard(coord *update.ShutdownCoordinator) *sync.Once {
	if actual, ok := teardownOnce.Load(coord); ok {
		return actual.(*sync.Once)
	}
	actual, _ := teardownOnce.LoadOrStore(coord, &sync.Once{})
	return actual.(*sync.Once)
}

type turnJoiner interface {
	StopWithin(grace time.Duration) error
}

func runGracefulShutdown(coord *update.ShutdownCoordinator, al turnJoiner, cancel func()) {
	once := teardownGuard(coord)
	once.Do(func() {
		results := coord.RunAll(context.Background())
		for name, err := range results {
			if err != nil {
				logger.WarnCF("gateway", "Shutdown hook reported an error", map[string]interface{}{
					"hook":  name,
					"error": err.Error(),
				})
			}
		}
		if cancel != nil {
			cancel()
		}
		if al != nil {
			if err := al.StopWithin(finalTurnJoinGrace); err != nil {
				logger.WarnCF("gateway", "Graceful teardown finished with turns still in flight", map[string]interface{}{
					"error": err.Error(),
				})
			}
		}
	})
}

var finalTurnJoinGrace = 5 * time.Second

var instanceLockHandoffTimeout = 20 * time.Second

var instanceLockHandoffPoll = 100 * time.Millisecond

func acquireInstanceLock(path string) (*lockfile.Lock, error) {
	if os.Getenv(update.RestartChildEnvKey) != "1" {
		return lockfile.Acquire(path)
	}

	deadline := time.Now().Add(instanceLockHandoffTimeout)
	var lastErr error
	for {
		lock, err := lockfile.Acquire(path)
		if err == nil {
			return lock, nil
		}
		var arErr *lockfile.AlreadyRunningError
		if !errors.As(err, &arErr) {
			return nil, err
		}
		lastErr = err
		if time.Now().Add(instanceLockHandoffPoll).After(deadline) {
			break
		}
		logger.InfoCF("gateway", "Waiting for previous instance to release the lock", map[string]interface{}{
			"lock": path,
			"pid":  arErr.PID,
		})
		time.Sleep(instanceLockHandoffPoll)
	}

	return nil, fmt.Errorf("previous gateway instance (lock %s) did not release it within %s: %w",
		path, instanceLockHandoffTimeout, lastErr)
}

func setupCronTool(executor tools.JobExecutor, al *agent.AgentLoop, msgBus *bus.MessageBus, workspace string, restrict bool, execTimeout time.Duration, config *config.Config) *cron.CronService {
	cronStorePath := filepath.Join(workspace, "cron", "jobs.json")

	cronService := cron.NewCronService(cronStorePath, nil)

	cronTool := tools.NewCronTool(cronService, executor, msgBus, workspace, restrict, execTimeout, config)
	cronTool.SetSessionExistsCallback(func(sessionKey string) bool {
		sm := al.SessionManager()
		if sm == nil {
			return false
		}
		return sm.SessionExists(sessionKey)
	})
	al.RegisterTool(cronTool)

	cronService.SetOnJob(func(job *cron.CronJob) (string, error) {
		result := cronTool.ExecuteJob(context.Background(), job)
		if strings.HasPrefix(result, "Error:") {
			return result, fmt.Errorf("%s", result)
		}
		return result, nil
	})

	return cronService
}

func listenGateway(host string, port int, restartChild bool) (net.Listener, error) {
	addr := fmt.Sprintf("%s:%d", host, port)

	ln, err := net.Listen("tcp", addr)
	if err == nil || !restartChild || !errors.Is(err, syscall.EADDRINUSE) {
		return ln, err
	}

	logger.InfoCF("gateway", "Waiting for the previous instance to release the listener", map[string]interface{}{
		"addr":    addr,
		"timeout": instanceLockHandoffTimeout.String(),
	})

	deadline := time.Now().Add(instanceLockHandoffTimeout)
	for {
		time.Sleep(instanceLockHandoffPoll)
		ln, err = net.Listen("tcp", addr)
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) {
			return ln, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("port %s is still in use %s after the restart handoff started: %w",
				addr, instanceLockHandoffTimeout, err)
		}
	}
}
