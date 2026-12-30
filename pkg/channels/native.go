package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/catalog"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/cron"
	"github.com/xilistudios/lele/pkg/keyring"
	"github.com/xilistudios/lele/pkg/locales"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/skills"
	"github.com/xilistudios/lele/pkg/update"
	"github.com/xilistudios/lele/pkg/utils"
)

const (
	ChannelName = "native"
)

type NativeChannel struct {
	base             *BaseChannel
	cfg              *config.NativeConfig
	auth             *AuthManager
	bus              *bus.MessageBus
	agentLoop        AgentProvidable
	approvalManager  *ApprovalManager
	running          bool
	stopped          bool
	wsClients        map[string]*WSClient
	restStreams      map[string]*restStreamSubscriber
	streamMessageIDs map[string]string

	loopCtx            context.Context
	loopCancel         context.CancelFunc
	activeLoops        atomic.Int64
	authReconcileEvery time.Duration
	leleDir            string
	configPath         string
	mu                 sync.RWMutex
	startTime          time.Time
	pinLimiter         *rateLimiter
	pairLimiter        *rateLimiter
	refreshLimiter     *rateLimiter
	apiLimiter         *rateLimiter
	wsMessageLimiter   *rateLimiter
	authLogLimiter     *rateLimiter
	wsTokenLimiter     *rateLimiter
	skillsLoader       *skills.SkillsLoader
	skillInstaller     *skills.SkillInstaller
	workspacePath      string
	reloadConfig       func() error
	reloadMCP          func()
	cronService        CronProvidable
	keyringService     *keyring.Service
	updateService      *update.Updater
	localesMgr         *locales.Manager

	outboundFlusher PeerFlusher

	subagentsCacheMu sync.Mutex
	subagentsCached  *subagentsCache

	routeResolver func() *NativeChannel

	mcpAuthFlows     *mcpAuthFlows
	mcpAuthFlowsOnce sync.Once
}

type CronProvidable interface {
	ListJobs(includeDisabled bool) []cron.CronJob
	GetJob(jobID string) *cron.CronJob
	AddJob(name string, schedule cron.CronSchedule, message string, deliver bool, channel, to string) (*cron.CronJob, error)
	UpdateJob(job *cron.CronJob) error
	RemoveJob(jobID string) bool
	EnableJob(jobID string, enabled bool) *cron.CronJob
	RunJobNow(jobID string) error
	Status() map[string]interface{}
}

func (n *NativeChannel) SetCronService(cs CronProvidable) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cronService = cs
}

func (n *NativeChannel) SetKeyringService(ks *keyring.Service) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.keyringService = ks
}

func (n *NativeChannel) SetReloadConfig(fn func() error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.reloadConfig = fn
}

func (n *NativeChannel) SetReloadMCP(fn func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.reloadMCP = fn
}

func (nc *NativeChannel) RegisterDesktopClient(token, refreshToken string) error {
	if nc == nil || nc.auth == nil {
		return fmt.Errorf("native channel not initialized")
	}
	return nc.auth.RegisterDesktopClient(token, refreshToken)
}

type WSClient struct {
	ID            string
	Conn          *websocket.Conn
	ClientInfo    *ClientInfo
	SessionKey    string
	Subscriptions map[string]bool
	SendChan      chan []byte
	closed        bool

	doneClosed func() bool

	reconnecting   bool
	disconnectedAt time.Time
	pendingMsgs    []json.RawMessage
	maxPendingMsgs int
	reconnectTimer *time.Timer
	mu             sync.Mutex

	done chan struct{}

	activeWriteLoops atomic.Int64
}

func rateOr(value, def int) int {
	if value <= 0 {
		return def
	}
	return value
}

func IsLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if len(host) > 2 && host[0] == '[' && host[len(host)-1] == ']' {
		host = host[1 : len(host)-1]
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func NewNativeChannel(cfg *config.Config, messageBus *bus.MessageBus, agentLoop AgentProvidable, approvalManager *ApprovalManager) (*NativeChannel, error) {
	nativeCfg := cfg.Channels.Native

	if nativeCfg.LeleDir == "" {
		nativeCfg.LeleDir = config.GetLeleDir()
	}
	leleDir := nativeCfg.LeleDir

	auth, err := NewAuthManager(&nativeCfg, leleDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create auth manager: %w", err)
	}

	base := NewBaseChannel(ChannelName, nativeCfg, messageBus, []string{})

	var pinLimiter, pairLimiter, refreshLimiter, apiLimiter, wsMessageLimiter *rateLimiter
	if rl := nativeCfg.RateLimit; rl.Enabled {
		pinLimiter = newRateLimiter(rateOr(rl.PinPerMinute, config.DefaultNativeRateLimitPinPerMinute), time.Minute)
		pairLimiter = newRateLimiter(rateOr(rl.PairPerMinute, config.DefaultNativeRateLimitPairPerMinute), time.Minute)
		refreshLimiter = newRateLimiter(rateOr(rl.RefreshPerMinute, config.DefaultNativeRateLimitRefreshPerMinute), time.Minute)
		apiLimiter = newRateLimiter(rateOr(rl.APIPerMinute, config.DefaultNativeRateLimitAPIPerMinute), time.Minute)
		wsMessageLimiter = newRateLimiter(rateOr(rl.WSMessagesPerMinute, config.DefaultNativeRateLimitWSMessagesPerMinute), time.Minute)
	}
	authLogLimiter := newRateLimiter(6, time.Minute)
	wsTokenLimiter := newRateLimiter(1, time.Hour)

	workspacePath := cfg.WorkspacePath()
	globalSkillsDir := filepath.Join(leleDir, "skills")
	builtinSkillsDir := filepath.Join(leleDir, "lele", "skills")
	directorySkillsDir := ""
	agentsSkillsDir := ""
	if wd, err := os.Getwd(); err == nil {
		directorySkillsDir = filepath.Join(wd, ".lele", "skills")
		agentsSkillsDir = filepath.Join(wd, ".agents", "skills")
	}

	skillsLoader := skills.NewSkillsLoader(workspacePath, globalSkillsDir, builtinSkillsDir, directorySkillsDir, agentsSkillsDir)
	skillInstaller := skills.NewSkillInstaller(workspacePath).WithCatalogURL(cfg.Skills.CatalogURL)

	return &NativeChannel{
		base:             base,
		cfg:              &nativeCfg,
		auth:             auth,
		bus:              messageBus,
		agentLoop:        agentLoop,
		approvalManager:  approvalManager,
		wsClients:        make(map[string]*WSClient),
		restStreams:      make(map[string]*restStreamSubscriber),
		leleDir:          leleDir,
		pinLimiter:       pinLimiter,
		pairLimiter:      pairLimiter,
		refreshLimiter:   refreshLimiter,
		apiLimiter:       apiLimiter,
		wsMessageLimiter: wsMessageLimiter,
		authLogLimiter:   authLogLimiter,
		wsTokenLimiter:   wsTokenLimiter,
		skillsLoader:     skillsLoader,
		skillInstaller:   skillInstaller,
		workspacePath:    workspacePath,
		subagentsCached:  newSubagentsCache(subagentsCacheTTL, subagentsCacheMaxKeys, time.Now),
	}, nil
}

func (n *NativeChannel) SetInboundSpooler(s InboundSpooler) {
	if n == nil || n.base == nil {
		return
	}
	n.base.SetInboundSpooler(s)
}

// adoptRuntime carries the wiring the gateway injects into a native channel
// onto the replacement built by a config reload. Config-derived state (auth
// store, rate limiters, skills loader, workspace) stays fresh from the new
// configuration on purpose: only the services that are wired once at startup
// are inherited, so a reload does not turn cron, secrets, updates, MCP reload
// and config reload into 503s until the gateway restarts.
func (n *NativeChannel) adoptRuntime(prev *NativeChannel) {
	prev.mu.RLock()
	cronService := prev.cronService
	keyringService := prev.keyringService
	updateService := prev.updateService
	reloadConfig := prev.reloadConfig
	reloadMCP := prev.reloadMCP
	outboundFlusher := prev.outboundFlusher
	prev.mu.RUnlock()

	n.mu.Lock()
	defer n.mu.Unlock()

	n.cronService = cronService
	n.keyringService = keyringService
	n.updateService = updateService
	n.reloadConfig = reloadConfig
	n.reloadMCP = reloadMCP
	n.outboundFlusher = outboundFlusher
}

var ErrPeerNotReady = errors.New("native: no live client for peer")

func (n *NativeChannel) SetOutboundFlusher(f PeerFlusher) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.outboundFlusher = f
}

func (n *NativeChannel) hasOutboundFlusher() bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.outboundFlusher != nil
}

func (n *NativeChannel) outboundFlusherSnapshot() PeerFlusher {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.outboundFlusher
}

func (n *NativeChannel) Name() string {
	return ChannelName
}

func (n *NativeChannel) getConfigPath() string {
	if n.configPath != "" {
		return n.configPath
	}
	return config.DefaultConfigPath()
}

func (n *NativeChannel) IsRunning() bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.running
}

func (n *NativeChannel) IsAllowed(senderID string) bool {
	return true
}

func (n *NativeChannel) Start(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()

	if n.running {
		return nil
	}

	n.startTime = time.Now()
	n.loopCtx, n.loopCancel = context.WithCancel(ctx)
	n.startLoop(n.loopCtx, n.runUploadCleanup)
	n.startLoop(n.loopCtx, n.runAuthRevocationReconcile)
	startCatalogPrefetch()

	n.stopped = false
	n.running = true
	n.base.setRunning(true)

	return nil
}

func (n *NativeChannel) startLoop(ctx context.Context, run func(context.Context)) {
	n.activeLoops.Add(1)
	go func() {
		defer n.activeLoops.Add(-1)
		run(ctx)
	}()
}

const loopJoinTimeout = 2 * time.Second

func (n *NativeChannel) waitForLoops() {
	n.mu.Lock()
	cancel := n.loopCancel
	n.loopCancel = nil
	n.mu.Unlock()

	if cancel == nil {
		return
	}
	cancel()

	deadline := time.Now().Add(loopJoinTimeout)
	for n.activeLoops.Load() > 0 {
		if time.Now().After(deadline) {
			logger.WarnCF("native", "stop: background loops did not exit in time", map[string]interface{}{
				"active": n.activeLoops.Load(),
			})
			return
		}
		time.Sleep(time.Millisecond)
	}
}

var catalogPrefetchOnce sync.Once

func startCatalogPrefetch() {
	catalogPrefetchOnce.Do(func() {
		catalog.Ensure()
		go func() {
			_ = catalog.LoadDiskCache("")
			if !catalog.HasCachedIndex() || !catalog.IsPrefetchFresh(0) {
				ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
				defer cancel()
				_ = catalog.Refresh(ctx, catalog.Options{})
			}
		}()
	})
}

func (n *NativeChannel) Stop(ctx context.Context) error {
	defer n.waitForLoops()

	n.mu.Lock()
	defer n.mu.Unlock()

	n.stopped = true
	if !n.running {
		return nil
	}

	for id, client := range n.wsClients {
		client.mu.Lock()
		client.closed = true
		if client.reconnectTimer != nil {
			client.reconnectTimer.Stop()
			client.reconnectTimer = nil
		}
		client.reconnecting = false
		closeDoneChan(client.done)
		client.mu.Unlock()
		if client.Conn != nil {
			client.Conn.Close()
		}
		delete(n.wsClients, id)
	}
	for id, stream := range n.restStreams {
		close(stream.ch)
		delete(n.restStreams, id)
	}

	n.pinLimiter.Stop()
	n.pairLimiter.Stop()
	n.refreshLimiter.Stop()
	n.apiLimiter.Stop()
	n.wsMessageLimiter.Stop()
	n.authLogLimiter.Stop()
	n.wsTokenLimiter.Stop()

	n.running = false
	n.base.setRunning(false)

	return nil
}

func (n *NativeChannel) runUploadCleanup(ctx context.Context) {
	uploadDir := filepath.Join(n.cfg.LeleDir, "tmp", "uploads")
	maxAge := time.Duration(n.cfg.UploadTTLHours) * time.Hour
	stagingDir := attachmentStagingDir(n.cfg.LeleDir)

	utils.CleanupOldUploads(uploadDir, maxAge)
	utils.CleanupOldUploads(stagingDir, maxAge)

	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			utils.CleanupOldUploads(uploadDir, maxAge)
			utils.CleanupOldUploads(stagingDir, maxAge)
		}
	}
}

func (n *NativeChannel) reconcileInterval() time.Duration {
	if n.authReconcileEvery > 0 {
		return n.authReconcileEvery
	}
	return authReconcileInterval
}

func (n *NativeChannel) runAuthRevocationReconcile(ctx context.Context) {
	if n.auth == nil {
		return
	}

	ticker := time.NewTicker(n.reconcileInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			revoked, err := n.auth.reconcileClientsWithStore()
			if err != nil {
				logger.WarnCF("native", "auth: client reconciliation failed", map[string]interface{}{
					"error": err.Error(),
				})
				continue
			}
			if len(revoked) > 0 {
				n.dropClientsForAuth(revoked)
			}
		}
	}
}

func (n *NativeChannel) dropClientsForAuth(authClientIDs []string) {
	revoked := make(map[string]struct{}, len(authClientIDs))
	for _, id := range authClientIDs {
		if id != "" {
			revoked[id] = struct{}{}
		}
	}
	if len(revoked) == 0 {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	for _, client := range n.wsClients {
		if client.ClientInfo == nil {
			continue
		}
		if _, ok := revoked[client.ClientInfo.ClientID]; !ok {
			continue
		}
		logger.InfoCF("native", "dropping WebSocket and stream of a revoked client", map[string]interface{}{
			"auth_client_id": client.ClientInfo.ClientID,
			"conn_id":        client.ID,
		})
		n.abandonWSClientLocked(client)
	}

	for id, sub := range n.restStreams {
		if _, ok := revoked[sub.clientID]; !ok {
			continue
		}
		logger.InfoCF("native", "dropping SSE stream of a revoked client", map[string]interface{}{
			"auth_client_id": sub.clientID,
			"stream_id":      id,
		})
		delete(n.restStreams, id)
		close(sub.ch)
	}
}

func (n *NativeChannel) Send(ctx context.Context, msg bus.OutboundMessage) error {
	sessionKey := msg.ChatID
	if n.agentLoop != nil {
		sessionKey = n.agentLoop.ResolveSessionKey(sessionKey)
	}

	if msg.SpoolID != 0 && n.hasOutboundFlusher() && !n.hasLiveClientFor(sessionKey) {
		return ErrPeerNotReady
	}

	n.dispatchOutboundMessage(msg)
	return nil
}

func (n *NativeChannel) ConsumesEvent(string) bool { return true }

type nativeRouteHandler func(*NativeChannel, http.ResponseWriter, *http.Request)

type nativeLimiterPicker func(*NativeChannel) *rateLimiter

const maxNativeRequestBodyBytes = 1 << 20

func pickPinLimiter(n *NativeChannel) *rateLimiter     { return n.pinLimiter }
func pickPairLimiter(n *NativeChannel) *rateLimiter    { return n.pairLimiter }
func pickRefreshLimiter(n *NativeChannel) *rateLimiter { return n.refreshLimiter }
func pickAPILimiter(n *NativeChannel) *rateLimiter     { return n.apiLimiter }

func limitNativeRequestBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxNativeRequestBodyBytes)
		next.ServeHTTP(w, r)
	})
}

// SetRouteResolver makes the handlers registered by RegisterRoutes resolve the
// native channel through fn at request time. Manager.ReloadConfig replaces the
// channel instance, so a mux bound to one instance would otherwise keep
// registering WebSocket clients and SSE subscribers into a stopped channel
// while the dispatcher fans out on its replacement.
func (n *NativeChannel) SetRouteResolver(fn func() *NativeChannel) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.routeResolver = fn
}

func (n *NativeChannel) resolveRouteChannel() *NativeChannel {
	n.mu.RLock()
	resolve := n.routeResolver
	n.mu.RUnlock()

	if resolve == nil {
		return n
	}
	return resolve()
}

func (n *NativeChannel) RegisterRoutes(mux *http.ServeMux) {
	RegisterNativeRoutes(mux, n.resolveRouteChannel)
}

// RegisterNativeRoutes binds the native API handlers to resolve, which is
// called once per request. A nil result answers 503 instead of serving through
// a channel the manager no longer holds.
func RegisterNativeRoutes(mux *http.ServeMux, resolve func() *NativeChannel) {
	rt := &nativeRouter{resolve: resolve}

	mux.HandleFunc("GET /api/v1/auth/pin", rt.authedRateLimited(pickPinLimiter, (*NativeChannel).handleGetPIN))
	mux.HandleFunc("POST /api/v1/auth/pair", rt.rateLimited(pickPairLimiter, (*NativeChannel).handlePair))
	mux.HandleFunc("POST /api/v1/auth/refresh", rt.rateLimited(pickRefreshLimiter, (*NativeChannel).handleRefresh))
	mux.HandleFunc("GET /api/v1/auth/status", rt.rateLimited(pickAPILimiter, (*NativeChannel).handleAuthStatus))
	mux.HandleFunc("GET /api/v1/auth/clients", rt.authed((*NativeChannel).handleListClients))
	mux.HandleFunc("DELETE /api/v1/auth/clients/{clientID}", rt.authed((*NativeChannel).handleRemoveClient))
	mux.HandleFunc("POST /api/v1/auth/logout", rt.authed((*NativeChannel).handleLogout))

	mux.HandleFunc("GET /api/v1/ws", rt.h((*NativeChannel).handleWebSocket))

	mux.HandleFunc("POST /api/v1/chat/send", rt.authedBody((*NativeChannel).handleChatSend))
	mux.HandleFunc("POST /api/v1/chat/send/stream", rt.authedBody((*NativeChannel).handleChatSendStream))
	mux.HandleFunc("GET /api/v1/chat/streams/{sessionKey}", rt.authed((*NativeChannel).handleStreamStatus))
	mux.HandleFunc("GET /api/v1/chat/streams/{sessionKey}/{messageID}", rt.authed((*NativeChannel).handleStreamState))
	mux.HandleFunc("GET /api/v1/chat/commands", rt.authed((*NativeChannel).handleChatCommands))
	mux.HandleFunc("GET /api/v1/chat/sessions", rt.authed((*NativeChannel).handleChatSessions))
	mux.HandleFunc("GET /api/v1/chat/sessions/meta", rt.authed((*NativeChannel).handleChatSessionsMeta))
	mux.HandleFunc("POST /api/v1/chat/sessions", rt.authedBody((*NativeChannel).handleCreateSession))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/{$}", rt.authed((*NativeChannel).handleChatSessionGet))
	mux.HandleFunc("DELETE /api/v1/chat/sessions/{sessionKey}/{$}", rt.authed((*NativeChannel).handleChatSessionDelete))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/clear", rt.authed((*NativeChannel).handleChatClear))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/approve", rt.authedBody((*NativeChannel).handleChatApprove))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/history", rt.authed((*NativeChannel).handleChatHistory))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/history/{subagentId}", rt.authed((*NativeChannel).handleChatHistory))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/model", rt.authed((*NativeChannel).handleSessionModel))
	mux.HandleFunc("PATCH /api/v1/chat/sessions/{sessionKey}/model", rt.authedBody((*NativeChannel).handleSessionModel))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/folder", rt.authed((*NativeChannel).handleSessionFolder))
	mux.HandleFunc("PATCH /api/v1/chat/sessions/{sessionKey}/folder", rt.authedBody((*NativeChannel).handleSessionFolder))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/agent", rt.authed((*NativeChannel).handleSessionAgent))
	mux.HandleFunc("PATCH /api/v1/chat/sessions/{sessionKey}/agent", rt.authedBody((*NativeChannel).handleSessionAgent))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/thinking", rt.authed((*NativeChannel).handleSessionThinking))
	mux.HandleFunc("PATCH /api/v1/chat/sessions/{sessionKey}/thinking", rt.authedBody((*NativeChannel).handleSessionThinking))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/name", rt.authed((*NativeChannel).handleSessionName))
	mux.HandleFunc("PATCH /api/v1/chat/sessions/{sessionKey}/name", rt.authedBody((*NativeChannel).handleSessionName))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/context", rt.authed((*NativeChannel).handleSessionContext))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/summary", rt.authed((*NativeChannel).handleSessionSummary))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/compact", rt.authed((*NativeChannel).handleSessionCompact))
	mux.HandleFunc("GET /api/v1/chat/sessions/{sessionKey}/subagents", rt.authed((*NativeChannel).handleSessionSubagents))
	mux.HandleFunc("GET /api/v1/chat/active", rt.authed((*NativeChannel).handleChatActive))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/stop", rt.authedBody((*NativeChannel).handleSessionStop))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/feedback", rt.authedBody((*NativeChannel).handleSessionFeedback))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/ask", rt.authedBody((*NativeChannel).handleSessionAsk))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/subagents/{taskID}/stop", rt.authedBody((*NativeChannel).handleSubagentStop))
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/subagents/{taskID}/feedback", rt.authedBody((*NativeChannel).handleSubagentFeedback))

	mux.HandleFunc("GET /api/v1/agents", rt.authed((*NativeChannel).handleAgents))
	mux.HandleFunc("GET /api/v1/agents/{agentID}", rt.authed((*NativeChannel).handleAgentInfo))
	mux.HandleFunc("GET /api/v1/agents/{agentID}/status", rt.authed((*NativeChannel).handleAgentStatus))
	mux.HandleFunc("GET /api/v1/agents/{agentID}/catalog", rt.authed((*NativeChannel).handleAgentCatalog))
	mux.HandleFunc("GET /api/v1/agents/{agentID}/files", rt.authed((*NativeChannel).handleAgentFiles))
	mux.HandleFunc("GET /api/v1/agents/{agentID}/files/{fileName}", rt.authed((*NativeChannel).handleAgentFileRead))
	mux.HandleFunc("PUT /api/v1/agents/{agentID}/files/{fileName}", rt.authedBody((*NativeChannel).handleAgentFileSave))

	mux.HandleFunc("PUT /api/v1/agents/{agentID}/skills/{name}/toggle", rt.authedBody((*NativeChannel).handleAgentSkillToggle))
	mux.HandleFunc("DELETE /api/v1/agents/{agentID}/skills/{name}", rt.authed((*NativeChannel).handleAgentSkillRemove))
	mux.HandleFunc("POST /api/v1/agents/{agentID}/skills/install", rt.authedBody((*NativeChannel).handleAgentSkillInstall))
	mux.HandleFunc("POST /api/v1/agents/{agentID}/skills/install-batch", rt.authedBody((*NativeChannel).handleAgentSkillInstallBatch))

	mux.HandleFunc("GET /api/v1/agents/{agentID}/commands", rt.authed((*NativeChannel).handleAgentCommands))
	mux.HandleFunc("GET /api/v1/agents/{agentID}/commands/{name}", rt.authed((*NativeChannel).handleAgentCommandDetail))
	mux.HandleFunc("POST /api/v1/agents/{agentID}/commands", rt.authedBody((*NativeChannel).handleAgentCommandCreate))
	mux.HandleFunc("PUT /api/v1/agents/{agentID}/commands/{name}", rt.authedBody((*NativeChannel).handleAgentCommandUpdate))
	mux.HandleFunc("DELETE /api/v1/agents/{agentID}/commands/{name}", rt.authed((*NativeChannel).handleAgentCommandDelete))

	mux.HandleFunc("GET /api/v1/config", rt.authed((*NativeChannel).handleGetConfig))
	mux.HandleFunc("PUT /api/v1/config", rt.authedBody((*NativeChannel).handlePutConfig))
	mux.HandleFunc("POST /api/v1/config/validate", rt.authedBody((*NativeChannel).handleValidateConfig))

	mux.HandleFunc("GET /api/v1/system/version", rt.authed((*NativeChannel).handleSystemVersion))
	mux.HandleFunc("GET /api/v1/system/updates/check", rt.authedRateLimited(pickAPILimiter, (*NativeChannel).handleUpdatesCheck))
	mux.HandleFunc("POST /api/v1/system/updates/apply", rt.authedBody((*NativeChannel).handleUpdatesApply))
	mux.HandleFunc("GET /api/v1/system/updates/status", rt.authed((*NativeChannel).handleUpdatesStatus))
	mux.HandleFunc("POST /api/v1/system/updates/rollback", rt.authed((*NativeChannel).handleUpdatesRollback))
	mux.HandleFunc("POST /api/v1/system/restart", rt.authed((*NativeChannel).handleSystemRestart))

	mux.HandleFunc("GET /api/v1/tools", rt.authed((*NativeChannel).handleTools))
	mux.HandleFunc("GET /api/v1/models", rt.authed((*NativeChannel).handleModels))
	mux.HandleFunc("GET /api/v1/providers/{name}/models", rt.authed((*NativeChannel).handleProviderModels))

	mux.HandleFunc("GET /api/v1/catalog/providers", rt.authed((*NativeChannel).handleCatalogProviders))
	mux.HandleFunc("GET /api/v1/catalog/models", rt.authed((*NativeChannel).handleCatalogModels))
	mux.HandleFunc("POST /api/v1/catalog/prefetch", rt.authedBody((*NativeChannel).handleCatalogPrefetch))

	mux.HandleFunc("GET /api/v1/skills", rt.authed((*NativeChannel).handleSkills))
	mux.HandleFunc("POST /api/v1/skills", rt.authedBody((*NativeChannel).handleSkillInstall))
	mux.HandleFunc("GET /api/v1/skills/available", rt.authed((*NativeChannel).handleSkillsAvailable))
	mux.HandleFunc("DELETE /api/v1/skills/{name}", rt.authed((*NativeChannel).handleSkillRemove))
	mux.HandleFunc("POST /api/v1/skills/scan", rt.authedBody((*NativeChannel).handleSkillScan))
	mux.HandleFunc("POST /api/v1/skills/install-batch", rt.authedBody((*NativeChannel).handleSkillInstallBatch))
	mux.HandleFunc("PUT /api/v1/skills/{name}/toggle", rt.authedBody((*NativeChannel).handleSkillToggle))
	mux.HandleFunc("GET /api/v1/skills/workspace-config", rt.authed((*NativeChannel).handleSkillWorkspaceConfig))

	mux.HandleFunc("GET /api/v1/mcp", rt.authed((*NativeChannel).handleMCPInventory))
	mux.HandleFunc("GET /api/v1/mcp/{layer}/{doc}", rt.authed((*NativeChannel).handleMCPRawDoc))
	mux.HandleFunc("PUT /api/v1/mcp/{layer}/raw", rt.authedBody((*NativeChannel).handleMCPRawPut))
	mux.HandleFunc("PUT /api/v1/mcp/{layer}/servers/{name}/toggle", rt.authedBody((*NativeChannel).handleMCPToggle))
	mux.HandleFunc("POST /api/v1/mcp/validate", rt.authedBody((*NativeChannel).handleMCPValidate))

	mux.HandleFunc("POST /api/v1/mcp/servers/{name}/auth", rt.authedBody((*NativeChannel).handleMCPAuthStart))
	mux.HandleFunc("DELETE /api/v1/mcp/servers/{name}/auth", rt.authed((*NativeChannel).handleMCPAuthLogout))
	mux.HandleFunc("GET /api/v1/mcp/auth/{flow_id}", rt.authed((*NativeChannel).handleMCPAuthStatus))
	mux.HandleFunc("POST /api/v1/mcp/auth/{flow_id}/complete", rt.authedBody((*NativeChannel).handleMCPAuthComplete))
	mux.HandleFunc("DELETE /api/v1/mcp/auth/{flow_id}", rt.authed((*NativeChannel).handleMCPAuthCancel))
	mux.HandleFunc("GET /api/v1/status", rt.authed((*NativeChannel).handleStatus))
	mux.HandleFunc("GET /api/v1/channels", rt.authed((*NativeChannel).handleChannels))
	mux.HandleFunc("GET /api/v1/logs", rt.authed((*NativeChannel).handleLogs))
	mux.HandleFunc("GET /api/v1/logs/dates", rt.authed((*NativeChannel).handleLogsDates))

	mux.HandleFunc("GET /api/v1/background-exec", rt.authed((*NativeChannel).handleBackgroundExecs))
	mux.HandleFunc("GET /api/v1/background-exec/{id}/output", rt.authed((*NativeChannel).handleBackgroundExecOutput))
	mux.HandleFunc("POST /api/v1/background-exec/{id}/stop", rt.authed((*NativeChannel).handleBackgroundExecStop))
	mux.HandleFunc("GET /api/v1/background-exec/{id}/stream", rt.authed((*NativeChannel).handleBackgroundExecStream))

	mux.HandleFunc("GET /api/v1/cron", rt.authed((*NativeChannel).handleCronList))
	mux.HandleFunc("POST /api/v1/cron", rt.authedBody((*NativeChannel).handleCronCreate))
	mux.HandleFunc("GET /api/v1/cron/{id}", rt.authed((*NativeChannel).handleCronGet))
	mux.HandleFunc("PUT /api/v1/cron/{id}", rt.authedBody((*NativeChannel).handleCronUpdate))
	mux.HandleFunc("DELETE /api/v1/cron/{id}", rt.authed((*NativeChannel).handleCronDelete))
	mux.HandleFunc("POST /api/v1/cron/{id}/enable", rt.authed((*NativeChannel).handleCronEnable))
	mux.HandleFunc("POST /api/v1/cron/{id}/disable", rt.authed((*NativeChannel).handleCronDisable))
	mux.HandleFunc("POST /api/v1/cron/{id}/run", rt.authed((*NativeChannel).handleCronRun))

	mux.HandleFunc("GET /api/v1/secrets", rt.authed((*NativeChannel).handleSecretsList))
	mux.HandleFunc("POST /api/v1/secrets", rt.authedBody((*NativeChannel).handleSecretCreate))
	mux.HandleFunc("PUT /api/v1/secrets/{name}", rt.authedBody((*NativeChannel).handleSecretUpdate))
	mux.HandleFunc("GET /api/v1/secrets/status", rt.authed((*NativeChannel).handleSecretsStatus))
	mux.HandleFunc("GET /api/v1/secrets/audit", rt.authed((*NativeChannel).handleSecretsAudit))
	mux.HandleFunc("GET /api/v1/secrets/{name}", rt.authed((*NativeChannel).handleSecretGet))
	mux.HandleFunc("DELETE /api/v1/secrets/{name}", rt.authed((*NativeChannel).handleSecretDelete))

	mux.HandleFunc("POST /api/v1/files/upload", rt.authed((*NativeChannel).handleFileUpload))
	mux.HandleFunc("GET /api/v1/files/view", rt.h((*NativeChannel).handleFileView))
	mux.HandleFunc("GET /api/v1/files/view-secure", rt.authed((*NativeChannel).handleFileViewSecure))

	mux.HandleFunc("GET /api/v1/fs/list", rt.authed((*NativeChannel).handleFsList))

	mux.HandleFunc("GET /api/v1/locales", rt.authed((*NativeChannel).handleLocalesList))
	mux.HandleFunc("POST /api/v1/locales/refresh", rt.authed((*NativeChannel).handleLocalesRefresh))
	mux.HandleFunc("GET /api/v1/locales/{code}", rt.authed((*NativeChannel).handleLocaleGet))
	mux.HandleFunc("POST /api/v1/locales/{code}/install", rt.authedRateLimited(pickAPILimiter, (*NativeChannel).handleLocaleInstall))
	mux.HandleFunc("DELETE /api/v1/locales/{code}", rt.authed((*NativeChannel).handleLocaleUninstall))

}

type nativeRouter struct {
	resolve func() *NativeChannel
}

func (rt *nativeRouter) dispatch(build nativeRouteHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n := rt.resolve()
		if n == nil {
			writeError(w, http.StatusServiceUnavailable, "native channel is not available", "channel_unavailable")
			return
		}
		build(n, w, r)
	}
}

func (rt *nativeRouter) h(build nativeRouteHandler) http.HandlerFunc {
	return rt.dispatch(build)
}

func (rt *nativeRouter) authed(build nativeRouteHandler) http.HandlerFunc {
	return rt.dispatch(func(n *NativeChannel, w http.ResponseWriter, r *http.Request) {
		n.authMiddleware(nativeHandler(build, n)).ServeHTTP(w, r)
	})
}

func (rt *nativeRouter) authedBody(build nativeRouteHandler) http.HandlerFunc {
	return rt.dispatch(func(n *NativeChannel, w http.ResponseWriter, r *http.Request) {
		limitNativeRequestBody(n.authMiddleware(nativeHandler(build, n))).ServeHTTP(w, r)
	})
}

func (rt *nativeRouter) rateLimited(pick nativeLimiterPicker, build nativeRouteHandler) http.HandlerFunc {
	return rt.dispatch(func(n *NativeChannel, w http.ResponseWriter, r *http.Request) {
		n.rateLimitMiddleware(pick(n), nativeHandler(build, n)).ServeHTTP(w, r)
	})
}

func (rt *nativeRouter) authedRateLimited(pick nativeLimiterPicker, build nativeRouteHandler) http.HandlerFunc {
	return rt.dispatch(func(n *NativeChannel, w http.ResponseWriter, r *http.Request) {
		n.rateLimitMiddleware(pick(n), n.authMiddleware(nativeHandler(build, n))).ServeHTTP(w, r)
	})
}

func nativeHandler(build nativeRouteHandler, n *NativeChannel) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		build(n, w, r)
	})
}

func (n *NativeChannel) isOriginAllowed(origin string) bool {
	for _, allowedOrigin := range n.cfg.CORSOrigins {
		if origin == allowedOrigin {
			return true
		}
	}

	parsedOrigin, err := url.Parse(origin)
	if err != nil {
		return false
	}

	switch origin {
	case "tauri://localhost", "https://tauri.localhost":
		return true
	}

	if parsedOrigin.Scheme != "http" && parsedOrigin.Scheme != "https" {
		return false
	}
	originHost := parsedOrigin.Hostname()

	if originHost == "localhost" || originHost == "127.0.0.1" || originHost == "::1" {
		return true
	}

	serverHost := n.cfg.Host
	if serverHost == "" || serverHost == "0.0.0.0" || serverHost == "::" || serverHost == "*" {
		return false
	}
	return originHost == serverHost
}

func (n *NativeChannel) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}

	if parsedOrigin, err := url.Parse(origin); err == nil && parsedOrigin.Host == r.Host {
		return true
	}

	return n.isOriginAllowed(origin)
}

func (n *NativeChannel) authMiddleware(next http.Handler) http.Handler {
	reject := func(w http.ResponseWriter, r *http.Request, status int, message, code, reason string) {
		host := extractHost(r.RemoteAddr)
		if n.authLogLimiter.sample(host + "|auth") {
			log.Printf("WARNING: auth rejected %s %s from %s: %s (%s)", r.Method, r.URL.Path, host, reason, code)
		}
		writeError(w, status, message, code)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			reject(w, r, http.StatusUnauthorized, "missing authorization header", "auth_missing", "missing header")
			return
		}

		token := strings.TrimPrefix(authHeader, "Bearer ")
		if token == authHeader {
			reject(w, r, http.StatusUnauthorized, "invalid authorization format", "auth_invalid_format", "not a Bearer token")
			return
		}

		client, valid := n.auth.ValidateToken(token)
		if !valid {
			reject(w, r, http.StatusUnauthorized, "invalid or expired token", "auth_invalid_token", "unknown or expired token")
			return
		}

		n.auth.UpdateLastSeen(client.ClientID)

		r.Header.Set("X-Client-Id", client.ClientID)
		r.Header.Set("X-Device-Name", client.DeviceName)

		next.ServeHTTP(w, r)
	})
}

func (n *NativeChannel) sendWSEvent(sessionKey, event string, data interface{}) {
	if sessionKey == "" {
		n.broadcastAll(event, data)
		return
	}
	n.broadcastToSession(sessionKey, event, data)
}

func (n *NativeChannel) dispatchOutboundMessage(msg bus.OutboundMessage) {
	sessionKey := msg.ChatID
	if n.agentLoop != nil {
		sessionKey = n.agentLoop.ResolveSessionKey(sessionKey)
	}

	if len(msg.Attachments) > 0 {
		persisted := make([]bus.FileAttachment, len(msg.Attachments))
		copy(persisted, msg.Attachments)
		persistOutboundAttachments(persisted, n.cfg.LeleDir)
		msg.Attachments = persisted
		if n.agentLoop != nil {
			n.agentLoop.AddAttachmentMessage(sessionKey, msg.Content, attachmentsToProviders(persisted))
		}
	}

	switch msg.Event {
	case "message.stream":
		done := msg.Metadata["done"] == "true"
		if n.agentLoop != nil {
			if !done {
				n.agentLoop.AppendAssistantChunk(sessionKey, msg.Content)
			} else {
				n.agentLoop.FinalizeAssistantMessage(sessionKey)
			}
		}
		n.rememberStreamMessageID(sessionKey, msg.MessageID)
		n.emitNativeEvent(sessionKey, "message.stream",
			newWSStreamPayload(msg.MessageID, sessionKey, msg.Content, done, msg.Metadata), msg.MessageID)
		return
	case "message.thinking":
		if n.agentLoop != nil {
			n.agentLoop.AppendReasoningChunk(sessionKey, msg.Content)
		}
		n.rememberStreamMessageID(sessionKey, msg.MessageID)
		n.emitNativeEvent(sessionKey, "message.thinking",
			newWSThinkingPayload(msg.MessageID, sessionKey, msg.Content, msg.Metadata), msg.MessageID)
		return
	case "message.discard":
		n.emitNativeEvent(sessionKey, "message.discard", WSMessageDiscardPayload{
			MessageID:  msg.MessageID,
			SessionKey: sessionKey,
			Reason:     msg.Metadata["reason"],
		}, msg.MessageID)
		return
	case "llm.retry":
		n.emitNativeEvent(sessionKey, "llm.retry", WSLLMRetryPayload{
			SessionKey:  sessionKey,
			Attempt:     metadataInt(msg.Metadata, "attempt"),
			MaxAttempts: metadataInt(msg.Metadata, "max_attempts"),
			WaitMS:      metadataInt64(msg.Metadata, "wait_ms"),
			Error:       msg.Metadata["error"],
			Provider:    msg.Metadata["provider"],
			Model:       msg.Metadata["model"],
		}, "")
		return
	case "tool.executing":
		var toolArgs map[string]interface{}
		if argsStr := msg.Metadata["arguments"]; argsStr != "" {
			_ = json.Unmarshal([]byte(argsStr), &toolArgs)
		}
		n.emitNativeEvent(sessionKey, "tool.executing", WSToolExecutingPayload{
			SessionKey:         sessionKey,
			Tool:               msg.Metadata["tool"],
			Action:             msg.Metadata["action"],
			Arguments:          toolArgs,
			SubagentSessionKey: msg.Metadata["subagent_session_key"],
			ToolCallID:         msg.Metadata["tool_call_id"],
		}, "")
		return
	case "tool.result":
		result := msg.Content
		if msg.Metadata != nil && msg.Metadata["result"] != "" {
			result = msg.Metadata["result"]
		}
		if msg.Metadata["tool"] == "spawn" {
			n.invalidateSubagentsCache(sessionKey)
		}
		n.emitNativeEvent(sessionKey, "tool.result", WSToolResultPayload{
			SessionKey:         sessionKey,
			Tool:               msg.Metadata["tool"],
			Result:             result,
			SubagentSessionKey: msg.Metadata["subagent_session_key"],
			ToolCallID:         msg.Metadata["tool_call_id"],
		}, "")
		return
	case "subagent.result":
		n.invalidateSubagentsCache(sessionKey)
		n.emitNativeEvent(sessionKey, "subagent.result", WSToolResultPayload{
			SessionKey:         sessionKey,
			Tool:               msg.Metadata["tool"],
			Result:             msg.Metadata["result"],
			SubagentSessionKey: msg.Metadata["subagent_session_key"],
			ToolCallID:         msg.Metadata["tool_call_id"],
		}, "")
		return
	case "history.updated":
		sessionName := ""
		if n.agentLoop != nil {
			sessionName = n.agentLoop.GetName(sessionKey)
		}
		payload := map[string]interface{}{
			"session_key": sessionKey,
			"name":        sessionName,
		}
		if reason := msg.Metadata["reason"]; reason != "" {
			payload["reason"] = reason
		}
		n.emitNativeEvent(sessionKey, "history.updated", payload, "")
		return
	case "group.status":
		n.emitNativeEvent(sessionKey, "group.status", WSGroupStatusPayload{
			SessionKey:   sessionKey,
			GroupID:      msg.Metadata["group_id"],
			Status:       msg.Metadata["status"],
			Participants: msg.Metadata["participants"],
		}, "")
		return
	case "group.turn":
		layer, _ := strconv.Atoi(msg.Metadata["layer"])
		turnIndex, _ := strconv.Atoi(msg.Metadata["turn_index"])
		n.emitNativeEvent(sessionKey, "group.turn", WSGroupTurnPayload{
			SessionKey: sessionKey,
			GroupID:    msg.Metadata["group_id"],
			Speaker:    msg.Metadata["speaker"],
			Label:      msg.Metadata["label"],
			Role:       msg.Metadata["role"],
			Layer:      layer,
			TurnIndex:  turnIndex,
			Content:    msg.Content,
		}, "")
		return
	case "group.complete":
		layers, _ := strconv.Atoi(msg.Metadata["layers"])
		totalTokens, _ := strconv.Atoi(msg.Metadata["total_tokens"])
		n.emitNativeEvent(sessionKey, "group.complete", WSGroupCompletePayload{
			SessionKey:  sessionKey,
			GroupID:     msg.Metadata["group_id"],
			Strategy:    msg.Metadata["strategy"],
			Layers:      layers,
			TotalTokens: totalTokens,
			Content:     msg.Content,
		}, "")
		return
	case "group.tool":
		layer, _ := strconv.Atoi(msg.Metadata["layer"])
		turnIndex, _ := strconv.Atoi(msg.Metadata["turn_index"])
		n.emitNativeEvent(sessionKey, "group.tool", WSGroupToolPayload{
			SessionKey: sessionKey,
			GroupID:    msg.Metadata["group_id"],
			Speaker:    msg.Metadata["speaker"],
			Label:      msg.Metadata["label"],
			Layer:      layer,
			TurnIndex:  turnIndex,
			ToolCallID: msg.Metadata["tool_call_id"],
			Tool:       msg.Metadata["tool"],
			Status:     msg.Metadata["status"],
			Arguments:  msg.Metadata["arguments"],
			Result:     msg.Metadata["result"],
		}, "")
		return
	case "approval.request":
		n.emitNativeEvent(sessionKey, "approval.request", WSApprovalRequestPayload{
			ID:      msg.Metadata["id"],
			Command: msg.Metadata["command"],
			Reason:  msg.Metadata["reason"],
		}, "")
		return
	case "command.applied":
		n.emitNativeEvent(sessionKey, "command.applied", WSCommandAppliedPayload{
			SessionKey:  sessionKey,
			Command:     msg.Metadata["command"],
			Description: msg.Metadata["description"],
			Args:        msg.Metadata["args"],
			Agent:       msg.Metadata["agent"],
			Model:       msg.Metadata["model"],
			Source:      msg.Metadata["source"],
		}, "")
		return
	case "turn.end":
		return
	}

	messageID := msg.MessageID
	if messageID == "" {
		messageID = uuid.New().String()
	}

	isErrorMessage := msg.Metadata["error"] == "true"

	alreadyStreamed := n.agentLoop != nil && n.agentLoop.HasStreamedContent(sessionKey)

	if alreadyStreamed {
		n.emitNativeEvent(sessionKey, "message.complete", WSMessageCompletePayload{
			MessageID:   messageID,
			SessionKey:  sessionKey,
			Content:     msg.Content,
			Attachments: attachmentsToMaps(msg.Attachments),
			Error:       isErrorMessage,
		}, messageID)

		n.emitNativeEvent(sessionKey, "history.updated", map[string]interface{}{
			"session_key": sessionKey,
			"name":        n.agentLoop.GetName(sessionKey),
		}, "")
		return
	}

	if msg.Content != "" {
		n.emitNativeEvent(sessionKey, "message.stream",
			newWSStreamPayload(messageID, sessionKey, msg.Content, true, msg.Metadata), messageID)
	}

	if msg.Content == "" && len(msg.Attachments) == 0 {
		var sessionName string
		if n.agentLoop != nil {
			sessionName = n.agentLoop.GetName(sessionKey)
		}
		n.emitNativeEvent(sessionKey, "message.complete", WSMessageCompletePayload{
			MessageID:   messageID,
			SessionKey:  sessionKey,
			Content:     "",
			Attachments: nil,
			Error:       isErrorMessage,
		}, messageID)

		n.emitNativeEvent(sessionKey, "history.updated", map[string]interface{}{
			"session_key": sessionKey,
			"name":        sessionName,
		}, "")
		return
	}

	n.emitNativeEvent(sessionKey, "message.complete", WSMessageCompletePayload{
		MessageID:   messageID,
		SessionKey:  sessionKey,
		Content:     msg.Content,
		Attachments: attachmentsToMaps(msg.Attachments),
		Error:       isErrorMessage,
	}, messageID)

	n.emitNativeEvent(sessionKey, "history.updated", map[string]interface{}{
		"session_key": sessionKey,
		"name":        n.agentLoop.GetName(sessionKey),
	}, "")
}

const (
	wsReconnectWindow = 30 * time.Second
	wsMaxPendingMsgs  = 512
)

// addWSClient registers a socket with this instance and reports whether the
// instance took it. Stop closes the client map exactly once, so a socket added
// after that has nothing that would ever deliver to it and nothing that would
// close it: its own write loop keeps answering pings, which looks healthy to the
// client while it receives nothing. A handshake that started before a reload
// resolved the old instance and lands here after its Stop; refusing the
// registration makes the client reconnect, which resolves the live instance.
func (n *NativeChannel) addWSClient(client *WSClient) bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	if n.stopped {
		return false
	}
	n.wsClients[client.ID] = client
	return true
}

// acceptsNewClients reports whether this instance can still take WebSocket
// clients and SSE subscribers, so a route resolved during a reload answers 503
// instead of registering into a channel whose Stop already ran.
func (n *NativeChannel) acceptsNewClients() bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return !n.stopped
}

func closeDoneChan(ch chan struct{}) {
	if ch == nil {
		return
	}
	defer func() { recover() }()
	close(ch)
}

func (n *NativeChannel) removeWSClient(clientID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if client, exists := n.wsClients[clientID]; exists {
		n.abandonWSClientLocked(client)
	}
}

func (n *NativeChannel) abandonWSClientLocked(client *WSClient) {
	client.mu.Lock()
	client.closed = true
	if client.reconnectTimer != nil {
		client.reconnectTimer.Stop()
		client.reconnectTimer = nil
	}
	client.reconnecting = false
	closeDoneChan(client.done)
	client.mu.Unlock()

	if client.Conn != nil {
		client.Conn.Close()
	}
	delete(n.wsClients, client.ID)
}

func (n *NativeChannel) removeAbandonedClients(ids []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, id := range ids {
		if client, exists := n.wsClients[id]; exists {
			n.abandonWSClientLocked(client)
		}
	}
}

func (n *NativeChannel) markWSClientReconnecting(client *WSClient) {
	client.mu.Lock()
	if !client.reconnecting {
		client.reconnecting = true
		client.disconnectedAt = time.Now()
		client.closed = false
		client.pendingMsgs = nil
		client.maxPendingMsgs = wsMaxPendingMsgs
	}
	closeDoneChan(client.done)
	client.done = make(chan struct{})

	oldConn := client.Conn
	if oldConn != nil && client.reconnecting {
		client.Conn = nil
	}
	client.mu.Unlock()
	if oldConn != nil {
		oldConn.Close()
	}

	client.mu.Lock()
	if client.reconnectTimer != nil {
		client.reconnectTimer.Stop()
	}
	client.reconnectTimer = time.AfterFunc(wsReconnectWindow, func() {
		n.removeWSClient(client.ID)
		logger.InfoCF("native", "WebSocket reconnect window expired", map[string]interface{}{
			"client_id": client.ID,
		})
	})
	client.mu.Unlock()

	logger.InfoCF("native", "WebSocket client entered reconnecting state", map[string]interface{}{
		"client_id":   client.ID,
		"session_key": client.SessionKey,
		"window_secs": int(wsReconnectWindow.Seconds()),
	})
}

func (n *NativeChannel) findReconnectingClient(userID string) *WSClient {
	n.mu.RLock()
	defer n.mu.RUnlock()
	for _, client := range n.wsClients {
		client.mu.Lock()
		isReconnecting := client.reconnecting
		matchesUser := client.ClientInfo != nil && client.ClientInfo.ClientID == userID
		client.mu.Unlock()
		if isReconnecting && matchesUser {
			return client
		}
	}
	return nil
}

func (n *NativeChannel) reconnectWSClient(client *WSClient, conn *websocket.Conn) []json.RawMessage {
	client.mu.Lock()
	if client.reconnectTimer != nil {
		client.reconnectTimer.Stop()
		client.reconnectTimer = nil
	}

	closeDoneChan(client.done)
	client.done = make(chan struct{})

	for {
		select {
		case <-client.SendChan:
		default:
			goto drained
		}
	}
drained:

	buffered := client.pendingMsgs

	client.Conn = conn
	client.reconnecting = false
	client.closed = false
	client.pendingMsgs = nil

	client.mu.Unlock()

	logger.InfoCF("native", "WebSocket client reconnected", map[string]interface{}{
		"client_id":       client.ID,
		"session_key":     client.SessionKey,
		"buffered_events": len(buffered),
	})

	return buffered
}

func (n *NativeChannel) hasLiveClientFor(sessionKey string) bool {
	n.mu.RLock()
	defer n.mu.RUnlock()

	for _, client := range n.wsClients {
		matches := sessionKeyMatches(client.SessionKey, sessionKey)
		if !matches {
			client.mu.Lock()
			subs := make([]string, 0, len(client.Subscriptions))
			for k := range client.Subscriptions {
				subs = append(subs, k)
			}
			client.mu.Unlock()
			for _, subKey := range subs {
				if sessionKeyMatches(subKey, sessionKey) {
					matches = true
					break
				}
			}
		}
		if !matches && n.agentLoop != nil && client.SessionKey != "" {
			resolved := n.agentLoop.ResolveSessionKey(client.SessionKey)
			matches = sessionKeyMatches(resolved, sessionKey)
		}
		if !matches {
			continue
		}

		client.mu.Lock()
		live := !client.reconnecting && !client.closed
		client.mu.Unlock()
		if live {
			return true
		}
	}
	return false
}

func (n *NativeChannel) broadcastToSession(sessionKey string, event string, data interface{}) {
	msg := WSMessage{
		Version: WSProtocolVersion,
		Event:   event,
		Data:    mustMarshal(data),
	}
	payload := mustMarshal(msg)

	n.mu.RLock()
	var targets []*WSClient
	for _, client := range n.wsClients {
		if sessionKeyMatches(client.SessionKey, sessionKey) {
			targets = append(targets, client)
			continue
		}
		client.mu.Lock()
		subs := make([]string, 0, len(client.Subscriptions))
		for k := range client.Subscriptions {
			subs = append(subs, k)
		}
		client.mu.Unlock()
		for _, subKey := range subs {
			if sessionKeyMatches(subKey, sessionKey) {
				targets = append(targets, client)
				goto nextClient
			}
		}
		if n.agentLoop != nil && client.SessionKey != "" {
			resolved := n.agentLoop.ResolveSessionKey(client.SessionKey)
			if sessionKeyMatches(resolved, sessionKey) {
				targets = append(targets, client)
			}
		}
	nextClient:
	}
	n.mu.RUnlock()

	found := 0
	cleanup := make([]string, 0)
	for _, client := range targets {
		if err := client.QueueSend(payload); err != nil {
			cleanup = append(cleanup, client.ID)
		} else {
			found++
		}
	}

	if len(cleanup) > 0 {
		n.removeAbandonedClients(cleanup)
	}

	if found == 0 && event == "approval.request" {
		logger.WarnCF("native", "No clients matched for approval broadcast, falling back to all clients", map[string]interface{}{
			"session_key": sessionKey,
			"event":       event,
			"clients":     len(n.wsClients),
		})
		n.broadcastAll(event, data)
	}
}

func (n *NativeChannel) broadcastAll(event string, data interface{}) {
	msg := WSMessage{
		Version: WSProtocolVersion,
		Event:   event,
		Data:    mustMarshal(data),
	}
	payload := mustMarshal(msg)

	n.mu.RLock()
	targets := make([]*WSClient, 0, len(n.wsClients))
	for _, client := range n.wsClients {
		targets = append(targets, client)
	}
	n.mu.RUnlock()

	cleanup := make([]string, 0)
	for _, client := range targets {
		if err := client.QueueSend(payload); err != nil {
			cleanup = append(cleanup, client.ID)
		}
	}

	if len(cleanup) > 0 {
		n.removeAbandonedClients(cleanup)
	}
}

func (n *NativeChannel) processAttachments(paths []string, sessionKey string) []bus.FileAttachment {
	uploadDir := filepath.Join(n.cfg.LeleDir, "tmp", "uploads")

	attachments := make([]bus.FileAttachment, 0, len(paths))
	for _, path := range paths {
		absPath, err := filepath.Abs(path)
		if err != nil {
			continue
		}

		absPath, err = filepath.EvalSymlinks(absPath)
		if err != nil {
			logger.WarnCF("native", "Attachment path cannot be resolved",
				map[string]interface{}{
					"session_key": sessionKey,
					"path":        path,
					"error":       err.Error(),
				})
			continue
		}

		if !isContainedIn(absPath, uploadDir) {
			logger.WarnCF("native", "Attachment path outside upload directory rejected",
				map[string]interface{}{
					"session_key":   sessionKey,
					"path":          path,
					"resolved_path": absPath,
				})
			continue
		}

		info, err := os.Stat(absPath)
		if err != nil {
			logger.WarnCF("native", "Attachment file not accessible, skipping",
				map[string]interface{}{
					"session_key": sessionKey,
					"path":        path,
				})
			continue
		}

		if info.Size() > n.cfg.MaxUploadSizeMB*1024*1024 {
			logger.WarnCF("native", "Attachment file too large, skipping",
				map[string]interface{}{
					"session_key": sessionKey,
					"path":        path,
					"size":        info.Size(),
				})
			continue
		}

		mimeType := detectMimeType(absPath)

		attachments = append(attachments, bus.FileAttachment{
			Path:      absPath,
			Name:      filepath.Base(absPath),
			MIMEType:  mimeType,
			Kind:      "file",
			Temporary: isContainedIn(absPath, uploadDir),
		})
	}
	return attachments
}

const maxSubagentOwnershipDepth = 8

func (n *NativeChannel) validateSessionOwnership(clientID, sessionKey string) bool {
	if n.auth == nil {
		return false
	}

	client, ok := n.auth.GetClient(clientID)
	if !ok {
		return false
	}
	if client.ClientID == LocalCLIClientID {
		return true
	}
	if n.clientOwnsKey(client, sessionKey) {
		return true
	}

	// Trust model: per-client isolation protects user-attributed native chat sessions
	// (bare UUIDs and native:<clientID>:... keys). Installation-scoped sessions carry no
	// user attribution — heartbeat/cron automation and channel conversations such as
	// agent:main:telegram:direct:<id> — so every paired client reads and drives them;
	// the console lists them, replies into them, approves their tool calls and rebinds
	// their agent/model.
	if isInstallationScopedKey(sessionKey) {
		return true
	}

	for depth := 0; depth < maxSubagentOwnershipDepth && isSubagentKey(sessionKey); depth++ {
		if n.agentLoop == nil {
			return false
		}
		parent := n.agentLoop.GetSubagentParentSessionKey(sessionKey)
		if parent == "" {
			return false
		}
		if n.clientOwnsKey(client, parent) {
			return true
		}
		sessionKey = parent
	}

	return false
}

func (n *NativeChannel) clientOwnsKey(client *ClientInfo, key string) bool {
	if client == nil || key == "" {
		return false
	}

	for _, owned := range client.SessionKeys {
		if n.keysShareSession(owned, key) {
			return true
		}
	}

	return false
}

func (n *NativeChannel) keysShareSession(owned, requested string) bool {
	if sessionKeyMatches(owned, requested) {
		return true
	}
	resolvedRequested := n.resolveSessionAlias(requested)
	return resolvedRequested != "" && n.resolveSessionAlias(owned) == resolvedRequested
}

func (n *NativeChannel) resolveSessionAlias(sessionKey string) string {
	if n.agentLoop == nil || sessionKey == "" {
		return sessionKey
	}
	return n.agentLoop.ResolveSessionKey(sessionKey)
}

func isSubagentKey(sessionKey string) bool {
	if strings.HasPrefix(sessionKey, "subagent:") {
		return true
	}
	return strings.LastIndex(sessionKey, ":subagent-") > 0
}

func (c *WSClient) Send(data []byte) error {
	return c.QueueSend(data)
}

func (c *WSClient) QueueSend(data []byte) error {
	c.mu.Lock()
	done := c.done
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("client is closed")
	}
	if c.reconnecting {
		if len(c.pendingMsgs) >= c.maxPendingMsgs {
			c.mu.Unlock()
			return fmt.Errorf("reconnect buffer full, dropping message")
		}
		c.pendingMsgs = append(c.pendingMsgs, json.RawMessage(data))
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	timer := time.NewTimer(wsQueueSendTimeout)
	defer timer.Stop()

	select {
	case c.SendChan <- data:
		return nil
	case <-timer.C:
		c.mu.Lock()
		if !c.closed {
			c.closed = true
			if c.Conn != nil {
				c.Conn.Close()
			}
		}
		c.mu.Unlock()
		return fmt.Errorf("send timeout, client disconnected")
	case <-done:
		c.mu.Lock()
		if !c.closed {
			c.closed = true
			if c.Conn != nil {
				c.Conn.Close()
			}
		}
		c.mu.Unlock()
		return fmt.Errorf("client removed during send")
	}
}

func mustMarshal(v interface{}) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}

func attachmentsToMaps(attachments []bus.FileAttachment) []map[string]interface{} {
	result := make([]map[string]interface{}, 0, len(attachments))
	for _, a := range attachments {
		result = append(result, map[string]interface{}{
			"name":      a.Name,
			"path":      a.Path,
			"mime_type": a.MIMEType,
			"kind":      a.Kind,
			"caption":   a.Caption,
		})
	}
	return result
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, message string, code string) {
	writeJSON(w, status, APIError{
		Code:    code,
		Message: message,
		Error:   message,
	})
}

func getClientID(r *http.Request) string {
	return r.Header.Get("X-Client-Id")
}

func getQueryParam(r *http.Request, key string) string {
	return r.URL.Query().Get(key)
}

func (n *NativeChannel) handleBackgroundExecs(w http.ResponseWriter, r *http.Request) {
	includeCompleted := r.URL.Query().Get("include_completed") == "true"
	processes := n.agentLoop.GetBackgroundExecs(includeCompleted)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"processes": processes,
	})
}

func (n *NativeChannel) handleBackgroundExecOutput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required", "missing_id")
		return
	}

	tail := 0
	if tailStr := r.URL.Query().Get("tail"); tailStr != "" {
		fmt.Sscanf(tailStr, "%d", &tail)
	}

	output, status, elapsedMs, err := n.agentLoop.GetBackgroundExecOutput(id, tail)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "exec_not_found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id":         id,
		"output":     output,
		"status":     status,
		"elapsed_ms": elapsedMs,
	})
}

func (n *NativeChannel) handleBackgroundExecStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required", "missing_id")
		return
	}

	if err := n.agentLoop.StopBackgroundExec(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "exec_not_found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id":      id,
		"stopped": true,
	})
}

func (n *NativeChannel) handleBackgroundExecStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required", "missing_id")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, `{"error":"streaming not supported"}`, http.StatusInternalServerError)
		return
	}

	_, _, _, err := n.agentLoop.GetBackgroundExecOutput(id, 0)
	if err != nil {
		fmt.Fprintf(w, "data: %s\n\n", mustMarshal(map[string]interface{}{"error": err.Error()}))
		flusher.Flush()
		return
	}

	lastLen := 0

	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		logger.DebugCF("native", "bg exec stream: could not clear write deadline", map[string]interface{}{"error": err})
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	bgDeadline := time.After(24 * time.Hour)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-bgDeadline:
			return
		case <-ticker.C:
			output, status, elapsedMs, err := n.agentLoop.GetBackgroundExecOutput(id, 0)
			if err != nil {
				_ = sseGuardedWrite(w, []byte("data: "+string(mustMarshal(map[string]interface{}{"error": err.Error()}))+"\n\n"))
				flusher.Flush()
				return
			}

			if len(output) > lastLen {
				newOutput := output[lastLen:]
				data := mustMarshal(map[string]interface{}{
					"output":     newOutput,
					"status":     status,
					"elapsed_ms": elapsedMs,
				})
				if err := sseGuardedWrite(w, []byte("data: "+string(data)+"\n\n")); err != nil {
					return
				}
				flusher.Flush()
				lastLen = len(output)
			}

			if status != "running" && lastLen > 0 {
				data := mustMarshal(map[string]interface{}{
					"output":     "",
					"status":     status,
					"elapsed_ms": elapsedMs,
					"done":       true,
				})
				if err := sseGuardedWrite(w, []byte("data: "+string(data)+"\n\n")); err != nil {
					return
				}
				flusher.Flush()
				return
			}
		}
	}
}

type cronScheduleInput struct {
	Kind    string `json:"kind"`
	AtMS    *int64 `json:"atMs,omitempty"`
	EveryMS *int64 `json:"everyMs,omitempty"`
	Expr    string `json:"expr,omitempty"`
	TZ      string `json:"tz,omitempty"`
}

type cronSpawnInput struct {
	Task     string `json:"task"`
	Label    string `json:"label,omitempty"`
	AgentID  string `json:"agent_id,omitempty"`
	Guidance string `json:"guidance,omitempty"`
	Model    string `json:"model,omitempty"`
}

type cronJobInput struct {
	Name     string            `json:"name"`
	Enabled  *bool             `json:"enabled,omitempty"`
	Schedule cronScheduleInput `json:"schedule"`
	Message  json.RawMessage   `json:"message,omitempty"`
	Command  json.RawMessage   `json:"command,omitempty"`
	Deliver  *bool             `json:"deliver,omitempty"`
	Channel  string            `json:"channel,omitempty"`
	To       string            `json:"to,omitempty"`
	Spawn    json.RawMessage   `json:"spawn,omitempty"`
}

func parseStringField(raw json.RawMessage) (string, bool, error) {
	if raw == nil {
		return "", false, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return "", true, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", true, fmt.Errorf("invalid string field: %w", err)
	}
	return s, true, nil
}

func parseSpawnInput(raw json.RawMessage) (*cronSpawnInput, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return nil, true, nil
	}
	var in cronSpawnInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, true, fmt.Errorf("invalid spawn object: %w", err)
	}
	return &in, true, nil
}

func (n *NativeChannel) validateSpawnInput(in *cronSpawnInput) (*cron.SpawnConfig, error) {
	if in == nil {
		return nil, nil
	}
	task := strings.TrimSpace(in.Task)
	if task == "" {
		return nil, fmt.Errorf("spawn.task is required")
	}
	agentID := strings.TrimSpace(in.AgentID)
	if agentID != "" {
		found := false
		for _, id := range n.agentLoop.ListAvailableAgentIDs() {
			if id == agentID {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown agent %q", agentID)
		}
	}
	model := strings.TrimSpace(in.Model)
	if model != "" {
		if err := n.validateSpawnModel(model); err != nil {
			return nil, err
		}
	}
	return &cron.SpawnConfig{
		Task:     task,
		Label:    strings.TrimSpace(in.Label),
		AgentID:  agentID,
		Guidance: strings.TrimSpace(in.Guidance),
		Model:    model,
	}, nil
}

func (n *NativeChannel) validateSpawnModel(model string) error {
	ref := providers.ParseModelRef(model, "")
	if ref == nil {
		return fmt.Errorf("invalid model %q", model)
	}
	cfg := n.cfgSnapshot()
	if cfg == nil {
		return nil
	}
	resolved := cfg.Providers.ResolveModelAlias(model, cfg.Agents.Defaults.Provider)
	providerName := cfg.Agents.Defaults.Provider
	if idx := strings.Index(resolved, ":"); idx > 0 {
		providerName = resolved[:idx]
	}
	if providerName == "" {
		return nil
	}
	if _, err := providers.CreateProviderForCandidate(cfg, providerName); err != nil {
		return fmt.Errorf("model %q cannot be used: %w", model, err)
	}
	return nil
}

func (n *NativeChannel) cronAvailable(w http.ResponseWriter) bool {
	if n.cronService == nil {
		writeError(w, http.StatusServiceUnavailable, "cron service not available", "cron_unavailable")
		return false
	}
	return true
}

func (n *NativeChannel) handleCronList(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	includeDisabled := r.URL.Query().Get("include_disabled") == "true"
	jobs := n.cronService.ListJobs(includeDisabled)
	if jobs == nil {
		jobs = []cron.CronJob{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"jobs":   jobs,
		"status": n.cronService.Status(),
	})
}

func (n *NativeChannel) handleCronGet(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	id := r.PathValue("id")
	job := n.cronService.GetJob(id)
	if job == nil {
		writeError(w, http.StatusNotFound, "job not found", "cron_not_found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"job": job})
}

func (n *NativeChannel) handleCronCreate(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	var input cronJobInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "invalid_body")
		return
	}

	spawnIn, _, err := parseSpawnInput(input.Spawn)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_spawn")
		return
	}
	spawnConfig, err := n.validateSpawnInput(spawnIn)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_spawn")
		return
	}

	message, _, err := parseStringField(input.Message)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_body")
		return
	}
	command, _, err := parseStringField(input.Command)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_body")
		return
	}

	if message == "" && command == "" && spawnConfig == nil {
		writeError(w, http.StatusBadRequest, "message, command, or spawn task is required", "missing_message")
		return
	}

	schedule := cron.CronSchedule{
		Kind:    input.Schedule.Kind,
		AtMS:    input.Schedule.AtMS,
		EveryMS: input.Schedule.EveryMS,
		Expr:    input.Schedule.Expr,
		TZ:      input.Schedule.TZ,
	}
	if schedule.Kind == "" {
		writeError(w, http.StatusBadRequest, "schedule.kind is required (at|every|cron)", "missing_schedule")
		return
	}

	deliver := true
	if input.Deliver != nil {
		deliver = *input.Deliver
	}
	if command != "" || spawnConfig != nil {
		deliver = false
	}

	name := input.Name
	if name == "" {
		if spawnConfig != nil {
			name = spawnConfig.Task
		} else {
			name = message
		}
		if len(name) > 30 {
			name = name[:30]
		}
	}

	channel := input.Channel
	if channel == "" {
		channel = "native"
	}

	job, err := n.cronService.AddJob(name, schedule, message, deliver, channel, input.To)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "cron_add_failed")
		return
	}

	if command != "" {
		job.Payload.Command = command
	}
	if spawnConfig != nil {
		job.Payload.Spawn = spawnConfig
	}
	if command != "" || spawnConfig != nil {
		if err := n.cronService.UpdateJob(job); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "cron_add_failed")
			return
		}
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{"job": job})
}

func (n *NativeChannel) handleCronUpdate(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	id := r.PathValue("id")
	existing := n.cronService.GetJob(id)
	if existing == nil {
		writeError(w, http.StatusNotFound, "job not found", "cron_not_found")
		return
	}

	var input cronJobInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "invalid_body")
		return
	}

	if input.Name != "" {
		existing.Name = input.Name
	}
	if input.Enabled != nil {
		existing.Enabled = *input.Enabled
	}
	if input.Schedule.Kind != "" {
		existing.Schedule = cron.CronSchedule{
			Kind:    input.Schedule.Kind,
			AtMS:    input.Schedule.AtMS,
			EveryMS: input.Schedule.EveryMS,
			Expr:    input.Schedule.Expr,
			TZ:      input.Schedule.TZ,
		}
	}
	if msg, msgProvided, err := parseStringField(input.Message); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_body")
		return
	} else if msgProvided {
		existing.Payload.Message = msg
	}
	if cmd, cmdProvided, err := parseStringField(input.Command); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_body")
		return
	} else if cmdProvided {
		existing.Payload.Command = cmd
	}
	if input.Deliver != nil {
		existing.Payload.Deliver = *input.Deliver
	}
	if input.Channel != "" {
		existing.Payload.Channel = input.Channel
	}
	if input.To != "" {
		existing.Payload.To = input.To
	}
	if spawnIn, spawnProvided, err := parseSpawnInput(input.Spawn); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_spawn")
		return
	} else if spawnProvided {
		spawnConfig, err := n.validateSpawnInput(spawnIn)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "invalid_spawn")
			return
		}
		existing.Payload.Spawn = spawnConfig
	}

	if existing.Payload.Message == "" && existing.Payload.Command == "" && existing.Payload.Spawn == nil {
		writeError(w, http.StatusBadRequest, "message, command, or spawn task is required", "missing_message")
		return
	}
	if existing.Payload.Command != "" || existing.Payload.Spawn != nil {
		existing.Payload.Deliver = false
	}

	if err := n.cronService.UpdateJob(existing); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "cron_update_failed")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"job": existing})
}

func (n *NativeChannel) handleCronDelete(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	id := r.PathValue("id")
	if !n.cronService.RemoveJob(id) {
		writeError(w, http.StatusNotFound, "job not found", "cron_not_found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"id": id, "removed": true})
}

func (n *NativeChannel) handleCronEnable(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	id := r.PathValue("id")
	job := n.cronService.EnableJob(id, true)
	if job == nil {
		writeError(w, http.StatusNotFound, "job not found", "cron_not_found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"job": job})
}

func (n *NativeChannel) handleCronDisable(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	id := r.PathValue("id")
	job := n.cronService.EnableJob(id, false)
	if job == nil {
		writeError(w, http.StatusNotFound, "job not found", "cron_not_found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"job": job})
}

func (n *NativeChannel) handleCronRun(w http.ResponseWriter, r *http.Request) {
	if !n.cronAvailable(w) {
		return
	}
	id := r.PathValue("id")
	if err := n.cronService.RunJobNow(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "cron_run_failed")
		return
	}
	job := n.cronService.GetJob(id)
	writeJSON(w, http.StatusOK, map[string]interface{}{"id": id, "ran": true, "job": job})
}
