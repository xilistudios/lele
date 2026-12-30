package channels

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/store"
	"github.com/xilistudios/lele/pkg/utils/filelock"
)

type AuthManager struct {
	cfg       *config.NativeConfig
	store     *ClientStore
	storePath string
	mu        sync.RWMutex
	secret    string
	repo      *store.NativeClientRepo

	lastSlowReload time.Time

	storeModTime time.Time

	storeUnavailable string

	pendingRevocations map[string]struct{}

	removedClients map[string]struct{}
}

var ErrPairingUnavailable = errors.New("pairing unavailable")

const DesktopClientID = "desktop-local"

const LocalCLIClientID = "cli-local"

func NewAuthManager(cfg *config.NativeConfig, leleDir string) (*AuthManager, error) {
	secret, err := generateSecret()
	if err != nil {
		return nil, err
	}

	am := &AuthManager{
		cfg:       cfg,
		storePath: filepath.Join(leleDir, "native_clients.json"),
		secret:    secret,
	}

	if err := am.loadStore(); err != nil {
		logger.WarnCF("native", "Could not load client store, creating new", map[string]interface{}{
			"error": err.Error(),
		})
		am.store = &ClientStore{
			Clients:     make(map[string]*ClientInfo),
			PendingPINs: make(map[string]*PendingPIN),
		}
	}

	return am, nil
}

func (am *AuthManager) SetStore(repo *store.NativeClientRepo) {
	am.mu.Lock()
	defer am.mu.Unlock()

	am.repo = repo
	if repo == nil {
		return
	}

	am.storeUnavailable = ""

	if am.store != nil && len(am.store.Clients) > 0 {
		for id, client := range am.store.Clients {
			data, err := json.Marshal(client)
			if err != nil {
				logger.ErrorCF("native", fmt.Sprintf("SetStore: marshal client %s: %v", id, err), nil)
				continue
			}
			if err := repo.SetClient(id, string(data)); err != nil {
				logger.ErrorCF("native", fmt.Sprintf("SetStore: persist client %s: %v", id, err), nil)
			}
		}
	}

	if err := am.loadStore(); err != nil {
		logger.WarnCF("native", "SetStore: could not reload store from SQLite, keeping current in-memory store", map[string]interface{}{
			"error": err.Error(),
		})
	}
}

func (am *AuthManager) SetStoreUnavailable(err error) {
	am.mu.Lock()
	defer am.mu.Unlock()

	if err == nil {
		am.storeUnavailable = ""
		return
	}

	am.storeUnavailable = err.Error()
	logger.ErrorCF("native", "Pairing degraded: shared SQLite store is not open, PINs stored in it can neither be minted nor redeemed", map[string]interface{}{
		"error":  am.storeUnavailable,
		"effect": "POST /api/v1/auth/pair and GET /api/v1/auth/pin answer 503 store_unavailable",
	})
}

func (am *AuthManager) StoreUnavailable() (reason string, degraded bool) {
	am.mu.RLock()
	defer am.mu.RUnlock()

	return am.storeUnavailable, am.storeUnavailable != ""
}

func (am *AuthManager) StorageBackend() string {
	am.mu.RLock()
	defer am.mu.RUnlock()

	if am.repo != nil {
		return "sqlite"
	}
	return "json"
}

func (am *AuthManager) pairingUnavailableErrLocked() error {
	return fmt.Errorf("%w: this gateway could not open its SQLite store (%s) — pairing PINs live in that database, so none can be minted or redeemed here until the store is reachable again", ErrPairingUnavailable, am.storeUnavailable)
}

var errEntropyUnavailable = errors.New("crypto/rand unavailable")

var randRead = rand.Read

func readRandom(b []byte) error {
	if _, err := randRead(b); err != nil {
		return fmt.Errorf("%w: %v", errEntropyUnavailable, err)
	}
	return nil
}

func generateSecret() (string, error) {
	b := make([]byte, 32)
	if err := readRandom(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func generatePIN() (string, error) {
	b := make([]byte, 3)
	if err := readRandom(b); err != nil {
		return "", err
	}
	num := int(b[0])<<16 | int(b[1])<<8 | int(b[2])
	return fmt.Sprintf("%06d", num%1000000), nil
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if err := readRandom(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func generateClientID() (string, error) {
	b := make([]byte, 16)
	if err := readRandom(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (am *AuthManager) queueCredentialRevocationsLocked(next *ClientStore, revokeMissing bool) {
	if am.store == nil || next == nil {
		return
	}
	for id, current := range am.store.Clients {
		if current == nil {
			continue
		}
		updated, ok := next.Clients[id]
		if !ok || updated == nil {
			if revokeMissing {
				am.markPendingRevocationLocked(id)
			}
			continue
		}
		if current.TokenHash != updated.TokenHash || current.RefreshHash != updated.RefreshHash {
			am.markPendingRevocationLocked(id)
		}
	}
}

func (am *AuthManager) loadStore() error {
	if am.repo != nil {
		clients, err := am.repo.ListClients()
		if err != nil {
			return fmt.Errorf("list clients from sqlite: %w", err)
		}
		store := &ClientStore{
			Clients:     make(map[string]*ClientInfo, len(clients)),
			PendingPINs: make(map[string]*PendingPIN),
		}
		for id, clientJSON := range clients {
			info, err := parseStoredClient(id, clientJSON)
			if err != nil {
				logger.WarnCF("native", fmt.Sprintf("loadStore: unmarshal client %s: %v", id, err), nil)
				continue
			}
			store.Clients[id] = info
		}

		pinRows, err := am.repo.ListPendingPINs(time.Now().UnixNano())
		if err != nil {
			logger.WarnCF("native", "loadStore: could not list pending PINs from SQLite", map[string]interface{}{
				"error": err.Error(),
			})
		} else {
			for pin, blob := range pinRows {
				var pending PendingPIN
				if err := json.Unmarshal([]byte(blob), &pending); err != nil {
					logger.WarnCF("native", fmt.Sprintf("loadStore: unmarshal pending PIN %s: %v", pin, err), nil)
					continue
				}
				store.PendingPINs[pin] = &pending
			}
		}

		store.LastModified = time.Now()
		am.queueCredentialRevocationsLocked(store, false)
		am.store = store
		return nil
	}

	modTime := am.diskStoreModTime()
	data, err := os.ReadFile(am.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			am.store = &ClientStore{
				Clients:     make(map[string]*ClientInfo),
				PendingPINs: make(map[string]*PendingPIN),
			}
			am.storeModTime = time.Time{}
			return nil
		}
		return err
	}

	var store ClientStore
	if err := json.Unmarshal(data, &store); err != nil {
		return err
	}

	for clientID, client := range store.Clients {
		normalizeStoredClient(clientID, client)
	}
	am.queueCredentialRevocationsLocked(&store, true)
	am.store = &store
	am.storeModTime = modTime
	am.removedClients = nil
	am.cleanupExpired()
	return nil
}

func parseStoredClient(id, raw string) (*ClientInfo, error) {
	var info ClientInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil, err
	}
	return normalizeStoredClient(id, &info), nil
}

func normalizeStoredClient(id string, info *ClientInfo) *ClientInfo {
	if len(info.SessionKeys) == 0 {
		info.SessionKeys = []string{id}
	}
	info.ClientID = id
	return info
}

func (am *AuthManager) diskStoreModTime() time.Time {
	if am.storePath == "" {
		return time.Time{}
	}
	info, err := os.Stat(am.storePath)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func (am *AuthManager) saveStore() error {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.saveStoreUnlocked()
}

type pendingClientWrite struct {
	id      string
	payload string
}

func planClientWrites(clients map[string]*ClientInfo, stored map[string]string) ([]pendingClientWrite, error) {
	writes := make([]pendingClientWrite, 0, len(clients))

	for id, client := range clients {
		clientJSON, err := json.Marshal(client)
		if err != nil {
			return nil, fmt.Errorf("marshal client %s: %w", id, err)
		}
		if persisted, ok := stored[id]; ok && persisted == string(clientJSON) {
			continue
		}
		writes = append(writes, pendingClientWrite{id: id, payload: string(clientJSON)})
	}

	return writes, nil
}

func (am *AuthManager) saveStoreUnlocked() error {
	am.store.LastModified = time.Now()

	if am.repo != nil {
		existing, err := am.repo.ListClients()
		if err != nil {
			return fmt.Errorf("list clients for cleanup: %w", err)
		}
		for id := range existing {
			if _, ok := am.store.Clients[id]; !ok {
				if err := am.repo.DeleteClient(id); err != nil {
					return fmt.Errorf("delete stale client %s: %w", id, err)
				}
			}
		}
		writes, err := planClientWrites(am.store.Clients, existing)
		if err != nil {
			return err
		}
		for _, write := range writes {
			if err := am.repo.SetClient(write.id, write.payload); err != nil {
				return fmt.Errorf("save client %s: %w", write.id, err)
			}
		}
		return nil
	}

	dir := filepath.Dir(am.storePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	release, err := filelock.Acquire(am.storePath)
	if err != nil {
		return fmt.Errorf("lock client store: %w", err)
	}
	defer release()

	if err := am.adoptPersistedClientsLocked(); err != nil {
		return err
	}

	data, err := json.MarshalIndent(am.store, "", "  ")
	if err != nil {
		return err
	}

	tmpPath := am.storePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		return err
	}

	tmpInfo, err := os.Stat(tmpPath)
	if err != nil {
		return fmt.Errorf("stat client store temp file: %w", err)
	}
	if err := os.Rename(tmpPath, am.storePath); err != nil {
		return err
	}
	am.storeModTime = tmpInfo.ModTime()
	am.removedClients = nil
	return nil
}

func (am *AuthManager) adoptPersistedClientsLocked() error {
	data, err := os.ReadFile(am.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read persisted client store: %w", err)
	}

	var persisted ClientStore
	if err := json.Unmarshal(data, &persisted); err != nil {
		quarantined := am.storePath + ".corrupt-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if renameErr := os.Rename(am.storePath, quarantined); renameErr != nil {
			return fmt.Errorf("move aside unparsable client store: %w", renameErr)
		}
		logger.ErrorCF("native", "Client store could not be parsed, moved aside", map[string]interface{}{
			"error":      err.Error(),
			"quarantine": quarantined,
		})
		return nil
	}
	if am.store.Clients == nil {
		am.store.Clients = make(map[string]*ClientInfo)
	}

	for id, stored := range persisted.Clients {
		if stored == nil {
			continue
		}
		if _, removed := am.removedClients[id]; removed {
			continue
		}
		normalizeStoredClient(id, stored)

		memory, ok := am.store.Clients[id]
		if !ok {
			am.store.Clients[id] = stored
			continue
		}
		if !rotationSupersedes(memory, stored) {
			continue
		}
		adoptPersistedClient(memory, stored)
		if stored.TokenHash != memory.TokenHash || stored.RefreshHash != memory.RefreshHash {
			am.markPendingRevocationLocked(id)
		}
		am.store.Clients[id] = stored
	}
	return nil
}

func (am *AuthManager) cleanupExpired() {
	now := time.Now()

	for pin, pending := range am.store.PendingPINs {
		if now.After(pending.Expires) {
			delete(am.store.PendingPINs, pin)
		}
	}

	for clientID, client := range am.store.Clients {
		if now.After(client.Expires) {
			delete(am.store.Clients, clientID)
		}
	}
}

const maxPendingPINs = 10

const maxPINRetries = 20

func (am *AuthManager) uniquePINLocked() (string, error) {
	for i := 0; i < maxPINRetries; i++ {
		pin, err := generatePIN()
		if err != nil {
			return "", err
		}
		if _, exists := am.store.PendingPINs[pin]; !exists {
			return pin, nil
		}
	}
	return "", fmt.Errorf("generate PIN: exhausted %d retries due to collisions", maxPINRetries)
}

func (am *AuthManager) GeneratePIN(deviceName string) (*PendingPIN, error) {
	am.mu.Lock()
	defer am.mu.Unlock()

	if am.storeUnavailable != "" {
		return nil, am.pairingUnavailableErrLocked()
	}

	expiryMinutes := am.cfg.PinExpiryMinutes
	if expiryMinutes <= 0 {
		expiryMinutes = 5
	}

	if am.repo != nil {
		now := time.Now()
		nowNano := now.UnixNano()

		if deleted, err := am.repo.DeleteExpiredPendingPINs(nowNano); err != nil {
			logger.WarnCF("native", "GeneratePIN: DeleteExpiredPendingPINs failed", map[string]interface{}{
				"error": err.Error(),
			})
		} else if deleted > 0 {
			logger.DebugCF("native", fmt.Sprintf("GeneratePIN: purged %d expired pending PINs", deleted), nil)
		}

		count, err := am.repo.CountPendingPINs(nowNano)
		if err != nil {
			logger.WarnCF("native", "GeneratePIN: CountPendingPINs failed", map[string]interface{}{
				"error": err.Error(),
			})
		}
		if count >= maxPendingPINs {
			evictedPin, err := am.repo.EvictOldestPendingPIN(nowNano)
			if err != nil {
				logger.WarnCF("native", "GeneratePIN: EvictOldestPendingPIN failed", map[string]interface{}{
					"error": err.Error(),
				})
			} else if evictedPin != "" {
				var evictedDevice string
				var ageSeconds string
				if p, ok := am.store.PendingPINs[evictedPin]; ok {
					evictedDevice = p.DeviceName
					ageSeconds = time.Since(p.Created).Round(time.Second).String()
					delete(am.store.PendingPINs, evictedPin)
				}
				logger.WarnCF("native", "Pending PIN cap reached, evicted oldest pending PIN", map[string]interface{}{
					"evicted_device": evictedDevice,
					"age_seconds":    ageSeconds,
				})
			}
		}

		pin, err := generatePIN()
		if err != nil {
			return nil, err
		}
		createdAt := now.UnixNano()
		expiresAt := now.Add(time.Duration(expiryMinutes) * time.Minute).UnixNano()
		pendingJSON, _ := json.Marshal(&PendingPIN{
			PIN:        pin,
			DeviceName: deviceName,
			Created:    now,
			Expires:    now.Add(time.Duration(expiryMinutes) * time.Minute),
		})

		for i := 0; i < maxPINRetries; i++ {
			err := am.repo.InsertPendingPIN(pin, string(pendingJSON), createdAt, expiresAt)
			if err == nil {
				var pending PendingPIN
				json.Unmarshal(pendingJSON, &pending)
				am.store.PendingPINs[pin] = &pending
				return &pending, nil
			}
			if !errors.Is(err, store.ErrDuplicate) {
				logger.ErrorCF("native", "GeneratePIN: InsertPendingPIN failed", map[string]interface{}{
					"error": err.Error(),
				})
				return nil, fmt.Errorf("generate PIN: %w", err)
			}
			pin, err = generatePIN()
			if err != nil {
				return nil, err
			}
			pendingJSON, _ = json.Marshal(&PendingPIN{
				PIN:        pin,
				DeviceName: deviceName,
				Created:    now,
				Expires:    now.Add(time.Duration(expiryMinutes) * time.Minute),
			})
		}

		return nil, fmt.Errorf("generate PIN: exhausted %d retries due to collisions", maxPINRetries)
	}

	am.cleanupExpired()

	if len(am.store.PendingPINs) >= maxPendingPINs {
		oldestPIN := ""
		var oldest *PendingPIN
		for pin, pending := range am.store.PendingPINs {
			if oldest == nil || pending.Created.Before(oldest.Created) {
				oldestPIN = pin
				oldest = pending
			}
		}
		if oldest != nil {
			delete(am.store.PendingPINs, oldestPIN)
			logger.WarnCF("native", "Pending PIN cap reached, evicted oldest pending PIN", map[string]interface{}{
				"evicted_device": oldest.DeviceName,
				"age_seconds":    time.Since(oldest.Created).Round(time.Second).String(),
			})
		}
	}

	pin, err := am.uniquePINLocked()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	pending := &PendingPIN{
		PIN:        pin,
		DeviceName: deviceName,
		Created:    now,
		Expires:    now.Add(time.Duration(expiryMinutes) * time.Minute),
	}

	am.store.PendingPINs[pin] = pending

	if err := am.saveStoreUnlocked(); err != nil {
		logger.ErrorCF("native", "Failed to save store after generating PIN", map[string]interface{}{
			"error": err.Error(),
		})
	}

	return pending, nil
}

var errInvalidPIN = errors.New("invalid PIN")

const maxPairAttempts = 5

func (am *AuthManager) maxClients() int {
	if am.cfg.MaxClients <= 0 {
		return 5
	}
	return am.cfg.MaxClients
}

func resolveDeviceName(requested, fromPIN string) string {
	if requested != "" {
		return requested
	}
	if fromPIN != "" {
		return fromPIN
	}
	return "Unknown Device"
}

func deviceNameRejection(pinDeviceName, requested string) string {
	if pinDeviceName != "" && requested != "" && pinDeviceName != requested {
		return "device name mismatch"
	}
	if pinDeviceName == "" && strings.TrimSpace(requested) == "" {
		return "device_name is required"
	}
	return ""
}

func (am *AuthManager) newCredentials() (string, string, string, error) {
	clientID, err := generateClientID()
	if err != nil {
		return "", "", "", err
	}
	token, err := generateToken()
	if err != nil {
		return "", "", "", err
	}
	refreshToken, err := generateToken()
	if err != nil {
		return "", "", "", err
	}
	return clientID, token, refreshToken, nil
}

func (am *AuthManager) newClient(clientID, token, refreshToken, deviceName string) *ClientInfo {
	expiryDays := am.cfg.TokenExpiryDays
	if expiryDays <= 0 {
		expiryDays = 30
	}
	now := time.Now()
	return &ClientInfo{
		ClientID:    clientID,
		TokenHash:   hashToken(token),
		RefreshHash: hashToken(refreshToken),
		DeviceName:  deviceName,
		Created:     now,
		Expires:     now.AddDate(0, 0, expiryDays),
		LastSeen:    now,
		SessionKeys: []string{clientID},
	}
}

func (am *AuthManager) dropPendingPINLocked(pin string) {
	delete(am.store.PendingPINs, pin)
	if am.repo != nil {
		if err := am.repo.DeletePendingPIN(pin); err != nil {
			logger.ErrorCF("native", "Failed to delete pending PIN", map[string]interface{}{
				"error": err.Error(),
			})
		}
		return
	}
	if err := am.saveStoreUnlocked(); err != nil {
		logger.ErrorCF("native", "Failed to save store after deleting pending PIN", map[string]interface{}{
			"error": err.Error(),
		})
	}
}

func (am *AuthManager) persistPendingPINLocked(pin string, pending *PendingPIN) error {
	if am.repo == nil {
		return am.saveStoreUnlocked()
	}
	blob, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return am.repo.UpdatePendingPIN(pin, string(blob))
}

func (am *AuthManager) rejectPairAttemptLocked(pin string, pending *PendingPIN, requestedDevice, reason string) error {
	pending.Attempts++
	burned := pending.Attempts >= maxPairAttempts

	logger.WarnCF("native", "Pairing attempt rejected", map[string]interface{}{
		"reason":          reason,
		"device_name":     requestedDevice,
		"failed_attempts": pending.Attempts,
		"pin_burned":      burned,
	})

	if burned {
		am.dropPendingPINLocked(pin)
		return errInvalidPIN
	}

	if err := am.persistPendingPINLocked(pin, pending); err != nil {
		logger.ErrorCF("native", "Pairing attempt could not be counted; burning the PIN", map[string]interface{}{
			"reason": reason,
			"error":  err.Error(),
		})
		am.dropPendingPINLocked(pin)
	}
	return errInvalidPIN
}

func logPairingRejection(deviceName, reason string) {
	logger.WarnCF("native", "Pairing attempt rejected", map[string]interface{}{
		"reason":      reason,
		"device_name": deviceName,
	})
}

func (am *AuthManager) PairWithPIN(pin, deviceName string) (*ClientInfo, string, string, error) {
	am.mu.Lock()
	defer am.mu.Unlock()

	pin = strings.TrimSpace(pin)

	if am.storeUnavailable != "" {
		return nil, "", "", am.pairingUnavailableErrLocked()
	}

	if am.repo != nil {
		return am.pairWithPINSQLiteLocked(pin, deviceName)
	}
	return am.pairWithPINJSONLocked(pin, deviceName)
}

func (am *AuthManager) pairWithPINSQLiteLocked(pin, deviceName string) (*ClientInfo, string, string, error) {
	pendingJSON, expiresAt, found, err := am.repo.GetPendingPIN(pin)
	if err != nil {
		logger.ErrorCF("native", "PairWithPIN: GetPendingPIN failed", map[string]interface{}{
			"error": err.Error(),
		})
		return nil, "", "", errInvalidPIN
	}
	if !found {
		return nil, "", "", errInvalidPIN
	}

	var pending PendingPIN
	if err := json.Unmarshal([]byte(pendingJSON), &pending); err != nil {
		logger.WarnCF("native", fmt.Sprintf("PairWithPIN: unmarshal pending PIN: %v", err), nil)
		am.dropPendingPINLocked(pin)
		return nil, "", "", errInvalidPIN
	}

	if expiresAt <= time.Now().UnixNano() {
		logPairingRejection(deviceName, "PIN expired")
		am.dropPendingPINLocked(pin)
		return nil, "", "", errInvalidPIN
	}

	if reason := deviceNameRejection(pending.DeviceName, deviceName); reason != "" {
		return nil, "", "", am.rejectPairAttemptLocked(pin, &pending, deviceName, reason)
	}

	if deleted, err := am.repo.DeleteExpiredPendingPINs(time.Now().UnixNano()); err != nil {
		logger.WarnCF("native", "PairWithPIN: DeleteExpiredPendingPINs failed", map[string]interface{}{
			"error": err.Error(),
		})
	} else if deleted > 0 {
		logger.DebugCF("native", fmt.Sprintf("PairWithPIN: purged %d expired pending PINs", deleted), nil)
	}

	clientCount, err := am.repo.CountClients()
	if err != nil {
		logger.ErrorCF("native", "PairWithPIN: CountClients failed", map[string]interface{}{
			"error": err.Error(),
		})
		return nil, "", "", errInvalidPIN
	}
	if clientCount >= am.maxClients() {
		return nil, "", "", am.rejectPairAttemptLocked(pin, &pending, deviceName, "maximum clients reached")
	}

	clientID, token, refreshToken, err := am.newCredentials()
	if err != nil {
		return nil, "", "", err
	}

	_, taken, err := am.repo.TakePendingPIN(pin, time.Now().UnixNano())
	if err != nil {
		logger.ErrorCF("native", "PairWithPIN: TakePendingPIN failed", map[string]interface{}{
			"error": err.Error(),
		})
		return nil, "", "", errInvalidPIN
	}
	if !taken {
		logPairingRejection(deviceName, "PIN already redeemed")
		return nil, "", "", errInvalidPIN
	}

	delete(am.store.PendingPINs, pin)

	client := am.newClient(clientID, token, refreshToken, resolveDeviceName(deviceName, pending.DeviceName))
	am.store.Clients[clientID] = client

	if err := am.persistClientLocked(clientID); err != nil {
		delete(am.store.Clients, clientID)
		logger.ErrorCF("native", "Failed to save store after pairing; removing in-memory client", map[string]interface{}{
			"error": err.Error(),
		})
		return nil, "", "", errInvalidPIN
	}

	return client, token, refreshToken, nil
}

func (am *AuthManager) pairWithPINJSONLocked(pin, deviceName string) (*ClientInfo, string, string, error) {
	if err := am.loadStore(); err != nil {
		logger.WarnCF("native", "Could not reload store before pairing", map[string]interface{}{
			"error": err.Error(),
		})
	}

	pending, exists := am.store.PendingPINs[pin]
	if !exists {
		return nil, "", "", errInvalidPIN
	}

	if time.Now().After(pending.Expires) {
		logPairingRejection(deviceName, "PIN expired")
		am.dropPendingPINLocked(pin)
		return nil, "", "", errInvalidPIN
	}

	if reason := deviceNameRejection(pending.DeviceName, deviceName); reason != "" {
		return nil, "", "", am.rejectPairAttemptLocked(pin, pending, deviceName, reason)
	}

	am.cleanupExpired()

	if len(am.store.Clients) >= am.maxClients() {
		return nil, "", "", am.rejectPairAttemptLocked(pin, pending, deviceName, "maximum clients reached")
	}

	clientID, token, refreshToken, err := am.newCredentials()
	if err != nil {
		return nil, "", "", err
	}

	client := am.newClient(clientID, token, refreshToken, resolveDeviceName(deviceName, pending.DeviceName))
	am.store.Clients[clientID] = client
	delete(am.store.PendingPINs, pin)

	if err := am.saveStoreUnlocked(); err != nil {
		delete(am.store.Clients, clientID)
		am.store.PendingPINs[pin] = pending
		return nil, "", "", fmt.Errorf("save client store after pairing: %w", err)
	}

	return client, token, refreshToken, nil
}

func (am *AuthManager) RegisterDesktopClient(token, refreshToken string) error {
	if token == "" || refreshToken == "" {
		return fmt.Errorf("desktop token must not be empty")
	}

	am.mu.Lock()
	defer am.mu.Unlock()

	if am.store == nil {
		return fmt.Errorf("client store not initialized")
	}

	client := &ClientInfo{
		ClientID:    DesktopClientID,
		TokenHash:   hashToken(token),
		RefreshHash: hashToken(refreshToken),
		DeviceName:  "Lele Desktop",
		Created:     time.Now(),
		Expires:     time.Now().AddDate(10, 0, 0),
		LastSeen:    time.Now(),
		SessionKeys: []string{DesktopClientID},
	}

	am.store.Clients[DesktopClientID] = client

	if err := am.persistClientLocked(DesktopClientID); err != nil {
		logger.ErrorCF("native", "Failed to save store after registering desktop client", map[string]interface{}{
			"error": err.Error(),
		})
	}

	return nil
}

func (am *AuthManager) RegisterLocalCLIClient() (string, error) {
	am.mu.Lock()
	defer am.mu.Unlock()

	if am.store == nil {
		return "", fmt.Errorf("client store not initialized")
	}

	token, err := generateToken()
	if err != nil {
		return "", fmt.Errorf("generating access token: %w", err)
	}
	refreshToken, err := generateToken()
	if err != nil {
		return "", fmt.Errorf("generating refresh token: %w", err)
	}

	now := time.Now()
	client := &ClientInfo{
		ClientID:    LocalCLIClientID,
		TokenHash:   hashToken(token),
		RefreshHash: hashToken(refreshToken),
		DeviceName:  "Lele CLI",
		Created:     now,
		LastSeen:    now,
		Expires:     now.AddDate(10, 0, 0),
		SessionKeys: []string{LocalCLIClientID},
	}

	previous, hadPrevious := am.store.Clients[LocalCLIClientID]
	am.store.Clients[LocalCLIClientID] = client

	if err := am.persistClientLocked(LocalCLIClientID); err != nil {
		if hadPrevious {
			am.store.Clients[LocalCLIClientID] = previous
		} else {
			delete(am.store.Clients, LocalCLIClientID)
		}
		logger.ErrorCF("native", "Failed to save store after registering local CLI client", map[string]interface{}{
			"error": err.Error(),
		})
		return "", fmt.Errorf("persisting local CLI registration: %w", err)
	}

	return token, nil
}

func (am *AuthManager) ValidateToken(token string) (*ClientInfo, bool) {
	tokenHash := hashToken(token)

	am.mu.RLock()
	client := am.findClientByTokenHash(tokenHash)
	stale := client != nil && am.cliCredentialsStaleLocked(client)
	am.mu.RUnlock()

	if client != nil && !stale {
		return client, true
	}

	am.mu.Lock()
	defer am.mu.Unlock()

	if client := am.findClientByTokenHash(tokenHash); client != nil && !am.cliCredentialsStaleLocked(client) {
		return client, true
	}

	if !am.allowSlowReloadLocked(time.Now()) {
		return nil, false
	}

	if cliLocal, ok := am.store.Clients[LocalCLIClientID]; ok && am.cliCredentialsStaleLocked(cliLocal) {
		if err := am.refreshLocalCLIClientLocked(cliLocal); err != nil {
			logger.WarnCF("native", "ValidateToken: could not refresh the local CLI credential", map[string]interface{}{
				"error": err.Error(),
			})
			return nil, false
		}
		if client := am.findClientByTokenHash(tokenHash); client != nil {
			return client, true
		}
	}

	if err := am.loadStore(); err != nil {
		logger.WarnCF("native", "ValidateToken: could not reload client store", map[string]interface{}{
			"error": err.Error(),
		})
		return nil, false
	}

	if client := am.findClientByTokenHash(tokenHash); client != nil {
		return client, true
	}
	return nil, false
}

func (am *AuthManager) refreshLocalCLIClientLocked(memory *ClientInfo) error {
	persisted, err := am.fetchPersistedCLIClientLocked()
	if err != nil {
		return err
	}

	adoptPersistedClient(memory, persisted)
	am.store.Clients[LocalCLIClientID] = persisted

	if persisted.TokenHash != memory.TokenHash || persisted.RefreshHash != memory.RefreshHash {
		am.markPendingRevocationLocked(LocalCLIClientID)
	}
	return nil
}

var errCLIClientNotPersisted = errors.New("is no longer persisted")

func (am *AuthManager) fetchPersistedCLIClientLocked() (*ClientInfo, error) {
	if am.repo != nil {
		raw, found, err := am.repo.GetClient(LocalCLIClientID)
		if err != nil {
			return nil, fmt.Errorf("read local CLI client from sqlite: %w", err)
		}
		if !found {
			return nil, fmt.Errorf("local CLI client %s %w", LocalCLIClientID, errCLIClientNotPersisted)
		}
		return parseStoredClient(LocalCLIClientID, raw)
	}

	modTime := am.diskStoreModTime()
	data, err := os.ReadFile(am.storePath)
	if err != nil {
		return nil, fmt.Errorf("read client store: %w", err)
	}

	var stored ClientStore
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("parse client store: %w", err)
	}

	persisted, ok := stored.Clients[LocalCLIClientID]
	if !ok || persisted == nil {
		return nil, fmt.Errorf("local CLI client %s %w", LocalCLIClientID, errCLIClientNotPersisted)
	}

	am.storeModTime = modTime
	return normalizeStoredClient(LocalCLIClientID, persisted), nil
}

func (am *AuthManager) markPendingRevocationLocked(clientID string) {
	if am.pendingRevocations == nil {
		am.pendingRevocations = make(map[string]struct{})
	}
	am.pendingRevocations[clientID] = struct{}{}
}

func (am *AuthManager) takePendingRevocationsLocked() []string {
	if len(am.pendingRevocations) == 0 {
		return nil
	}
	ids := make([]string, 0, len(am.pendingRevocations))
	for id := range am.pendingRevocations {
		ids = append(ids, id)
	}
	am.pendingRevocations = nil
	return ids
}

func (am *AuthManager) cliCredentialsStaleLocked(client *ClientInfo) bool {
	if client.ClientID != LocalCLIClientID {
		return false
	}

	if am.repo != nil {
		raw, found, err := am.repo.GetClient(LocalCLIClientID)
		if err != nil {
			return true
		}
		if !found {
			return true
		}
		persisted, err := parseStoredClient(LocalCLIClientID, raw)
		if err != nil {
			return true
		}
		return persisted.TokenHash != client.TokenHash || persisted.RefreshHash != client.RefreshHash
	}

	diskModTime := am.diskStoreModTime()
	if diskModTime.IsZero() {
		return !am.storeModTime.IsZero()
	}
	return !diskModTime.Equal(am.storeModTime)
}

func (am *AuthManager) findClientByTokenHash(hash string) *ClientInfo {
	now := time.Now()
	for _, client := range am.store.Clients {
		if client.TokenHash != hash {
			continue
		}
		if now.After(client.Expires) {
			return nil
		}
		return client
	}
	return nil
}

const slowReloadMinInterval = 250 * time.Millisecond

var errRefreshUnavailable = errors.New("auth store reload suppressed, retry")

func (am *AuthManager) allowSlowReloadLocked(now time.Time) bool {
	if !am.lastSlowReload.IsZero() && now.Sub(am.lastSlowReload) < slowReloadMinInterval {
		return false
	}
	am.lastSlowReload = now
	return true
}

const authReconcileInterval = 15 * time.Second

func (am *AuthManager) reconcileClientsWithStore() ([]string, error) {
	am.mu.RLock()
	repo := am.repo
	am.mu.RUnlock()

	if repo == nil {
		am.mu.Lock()
		defer am.mu.Unlock()
		return am.reconcileJSONClientsLocked(), nil
	}

	rows, err := repo.ListClients()
	if err != nil {
		return nil, fmt.Errorf("list clients for reconciliation: %w", err)
	}

	am.mu.Lock()
	defer am.mu.Unlock()

	var dropped []string
	var rotated []string
	for id, client := range am.store.Clients {
		raw, ok := rows[id]
		if !ok {
			delete(am.store.Clients, id)
			dropped = append(dropped, client.ClientID)
			continue
		}
		persisted, err := parseStoredClient(id, raw)
		if err != nil {
			continue
		}
		if !rotationSupersedes(client, persisted) {
			continue
		}
		adoptPersistedClient(client, persisted)
		am.store.Clients[id] = persisted
		rotated = append(rotated, id)
	}
	if len(dropped) > 0 {
		logger.WarnCF("native", "auth: dropped clients revoked by another process", map[string]interface{}{
			"count":      len(dropped),
			"client_ids": dropped,
		})
	}
	if len(rotated) > 0 {
		logger.WarnCF("native", "auth: adopted credentials rotated by another process", map[string]interface{}{
			"count":      len(rotated),
			"client_ids": rotated,
		})
	}

	changed := append(dropped, rotated...)
	return am.appendPendingRevocationsLocked(changed), nil
}

func (am *AuthManager) reconcileJSONClientsLocked() []string {
	memory, inMemory := am.store.Clients[LocalCLIClientID]
	persisted, err := am.fetchPersistedCLIClientLocked()

	if errors.Is(err, errCLIClientNotPersisted) {
		if !inMemory {
			return am.takePendingRevocationsLocked()
		}
		delete(am.store.Clients, LocalCLIClientID)
		logger.WarnCF("native", "auth: dropped the local CLI client revoked by another process", map[string]interface{}{
			"client_id": LocalCLIClientID,
		})
		return am.appendPendingRevocationsLocked([]string{LocalCLIClientID})
	}
	if err != nil {
		logger.WarnCF("native", "auth: could not reconcile the local CLI credential", map[string]interface{}{
			"error": err.Error(),
		})
		return am.takePendingRevocationsLocked()
	}
	if !inMemory || !rotationSupersedes(memory, persisted) {
		return am.takePendingRevocationsLocked()
	}

	adoptPersistedClient(memory, persisted)
	am.store.Clients[LocalCLIClientID] = persisted
	logger.WarnCF("native", "auth: adopted credentials rotated by another process", map[string]interface{}{
		"client_ids": []string{LocalCLIClientID},
	})
	return am.appendPendingRevocationsLocked([]string{LocalCLIClientID})
}

func (am *AuthManager) appendPendingRevocationsLocked(changed []string) []string {
	for _, id := range am.takePendingRevocationsLocked() {
		if !slices.Contains(changed, id) {
			changed = append(changed, id)
		}
	}
	return changed
}

func rotationSupersedes(memory, persisted *ClientInfo) bool {
	if persisted.Created.After(memory.Created) {
		return true
	}
	if memory.Created.After(persisted.Created) {
		return false
	}
	return persisted.RotatedAt.After(memory.RotatedAt)
}

func adoptPersistedClient(memory, persisted *ClientInfo) {
	if seen := memory.effectiveLastSeen(); seen.After(persisted.effectiveLastSeen()) {
		persisted.touchLastSeen(seen)
	}
	for _, key := range memory.SessionKeys {
		if key == "" || slices.Contains(persisted.SessionKeys, key) {
			continue
		}
		persisted.SessionKeys = append(persisted.SessionKeys, key)
	}
}

const rotationGrace = 60 * time.Second

func (am *AuthManager) RefreshToken(refreshToken string) (*ClientInfo, string, string, error) {
	am.mu.Lock()
	defer am.mu.Unlock()

	refreshHash := hashToken(refreshToken)

	clientID, client := am.findClientByRefreshHash(refreshHash)

	reloadSuppressed := false
	if client == nil && am.repo != nil {
		if am.allowSlowReloadLocked(time.Now()) {
			if err := am.loadStore(); err != nil {
				logger.WarnCF("native", "RefreshToken: could not reload client store", map[string]interface{}{
					"error": err.Error(),
				})
			} else {
				clientID, client = am.findClientByRefreshHash(refreshHash)
			}
		} else {
			reloadSuppressed = true
		}
	}

	if client == nil {
		replayID, replayClient, age := am.findClientByPrevRefreshHash(refreshHash)
		if replayClient == nil {
			if reloadSuppressed {
				return nil, "", "", errRefreshUnavailable
			}
			return nil, "", "", fmt.Errorf("invalid refresh token")
		}

		replayed, newToken, newRefreshToken, err := am.rotateClientLocked(replayID, replayClient)
		if err != nil {
			return nil, "", "", err
		}

		replayClient.PrevRefreshHash = ""
		replayClient.PrevTokenHash = ""
		if err := am.persistClientLocked(replayID); err != nil {
			logger.ErrorCF("native", "Failed to persist consumed replay grace", map[string]interface{}{
				"client_id": replayID,
				"error":     err.Error(),
			})
		}

		logger.WarnCF("native", "refresh replay accepted within rotation grace", map[string]interface{}{
			"client_id":   replayID,
			"age_seconds": age.Round(time.Second).String(),
		})
		return replayed, newToken, newRefreshToken, nil
	}

	return am.rotateClientLocked(clientID, client)
}

func (am *AuthManager) findClientByRefreshHash(hash string) (string, *ClientInfo) {
	for id, client := range am.store.Clients {
		if client.RefreshHash == hash {
			return id, client
		}
	}
	return "", nil
}

func (am *AuthManager) findClientByPrevRefreshHash(hash string) (string, *ClientInfo, time.Duration) {
	now := time.Now()
	for id, client := range am.store.Clients {
		if client.PrevRefreshHash == "" || client.PrevRefreshHash != hash {
			continue
		}
		if age := now.Sub(client.RotatedAt); age <= rotationGrace {
			return id, client, age
		}
	}
	return "", nil, 0
}

func (am *AuthManager) rotateClientLocked(clientID string, client *ClientInfo) (*ClientInfo, string, string, error) {
	if time.Now().After(client.Expires) {
		delete(am.store.Clients, clientID)
		return nil, "", "", fmt.Errorf("client expired")
	}

	newToken, err := generateToken()
	if err != nil {
		return nil, "", "", err
	}
	newRefreshToken, err := generateToken()
	if err != nil {
		return nil, "", "", err
	}

	expiryDays := am.cfg.TokenExpiryDays
	if expiryDays <= 0 {
		expiryDays = 30
	}

	client.PrevTokenHash = client.TokenHash
	client.PrevRefreshHash = client.RefreshHash
	now := time.Now()
	client.RotatedAt = now

	client.TokenHash = hashToken(newToken)
	client.RefreshHash = hashToken(newRefreshToken)
	client.touchLastSeen(now)
	client.Expires = now.AddDate(0, 0, expiryDays)

	if err := am.persistClientLocked(clientID); err != nil {
		logger.ErrorCF("native", "Failed to save store after refresh", map[string]interface{}{
			"error": err.Error(),
		})
	}

	return client, newToken, newRefreshToken, nil
}

func (am *AuthManager) persistClientLocked(clientID string) error {
	if am.repo == nil {
		return am.saveStoreUnlocked()
	}

	client, ok := am.store.Clients[clientID]
	if !ok {
		logger.DebugCF("native", "persistClientLocked: client not in memory, nothing written", map[string]interface{}{
			"client_id": clientID,
		})
		return nil
	}

	data, err := json.Marshal(client)
	if err != nil {
		return fmt.Errorf("marshal client %s: %w", clientID, err)
	}
	if err := am.repo.SetClient(clientID, string(data)); err != nil {
		return fmt.Errorf("save client %s: %w", clientID, err)
	}
	am.store.LastModified = time.Now()
	return nil
}

func (am *AuthManager) UpdateLastSeen(clientID string) {
	am.mu.RLock()
	client, exists := am.store.Clients[clientID]
	am.mu.RUnlock()

	if !exists {
		return
	}

	client.touchLastSeen(time.Now())
}

func (c *ClientInfo) touchLastSeen(t time.Time) {
	c.lastSeenNanos.Store(t.UnixNano())
}

func (c *ClientInfo) effectiveLastSeen() time.Time {
	seen := c.LastSeen
	if nanos := c.lastSeenNanos.Load(); nanos > 0 {
		if hot := time.Unix(0, nanos); hot.After(seen) {
			seen = hot
		}
	}
	return seen
}

func (c *ClientInfo) snapshot() *ClientInfo {
	return &ClientInfo{
		ClientID:        c.ClientID,
		TokenHash:       c.TokenHash,
		RefreshHash:     c.RefreshHash,
		DeviceName:      c.DeviceName,
		Created:         c.Created,
		Expires:         c.Expires,
		LastSeen:        c.effectiveLastSeen(),
		SessionKeys:     append([]string(nil), c.SessionKeys...),
		PrevTokenHash:   c.PrevTokenHash,
		PrevRefreshHash: c.PrevRefreshHash,
		RotatedAt:       c.RotatedAt,
	}
}

func (c *ClientInfo) MarshalJSON() ([]byte, error) {
	type alias ClientInfo

	return json.Marshal(struct {
		*alias
		LastSeen time.Time `json:"last_seen"`
	}{(*alias)(c), c.effectiveLastSeen()})
}

func (am *AuthManager) TrackSessionKey(clientID, sessionKey string) {
	if sessionKey == "" {
		logger.DebugCF("native", "TrackSessionKey: empty session key, skipping", map[string]interface{}{
			"client_id": clientID,
		})
		return
	}

	am.mu.Lock()
	defer am.mu.Unlock()

	client, exists := am.store.Clients[clientID]
	if !exists {
		logger.DebugCF("native", "TrackSessionKey: client not found in store", map[string]interface{}{
			"client_id":   clientID,
			"session_key": sessionKey,
		})
		return
	}

	for _, existing := range client.SessionKeys {
		if existing == sessionKey {
			logger.DebugCF("native", "TrackSessionKey: session key already tracked", map[string]interface{}{
				"client_id":   clientID,
				"session_key": sessionKey,
				"total_keys":  len(client.SessionKeys),
			})
			return
		}
	}

	client.SessionKeys = append(client.SessionKeys, sessionKey)
	logger.InfoCF("native", "TrackSessionKey: new session key tracked", map[string]interface{}{
		"client_id":   clientID,
		"session_key": sessionKey,
		"total_keys":  len(client.SessionKeys),
	})
	if err := am.persistClientLocked(clientID); err != nil {
		logger.ErrorCF("native", "Failed to save store after tracking session", map[string]interface{}{
			"client_id":   clientID,
			"session_key": sessionKey,
			"error":       err.Error(),
		})
	}
}

func (am *AuthManager) GetClient(clientID string) (*ClientInfo, bool) {
	am.mu.RLock()
	defer am.mu.RUnlock()

	client, exists := am.store.Clients[clientID]
	if !exists {
		return nil, false
	}

	return client.snapshot(), true
}

func (am *AuthManager) RemoveClient(clientID string) error {
	am.mu.Lock()
	defer am.mu.Unlock()

	if _, exists := am.store.Clients[clientID]; !exists {
		return fmt.Errorf("client not found")
	}

	delete(am.store.Clients, clientID)

	var err error
	if am.repo != nil {
		err = am.repo.DeleteClient(clientID)
	} else {
		if am.removedClients == nil {
			am.removedClients = make(map[string]struct{})
		}
		am.removedClients[clientID] = struct{}{}
		err = am.saveStoreUnlocked()
	}
	if err != nil {
		logger.ErrorCF("native", "Failed to save store after removing client", map[string]interface{}{
			"error": err.Error(),
		})
	}

	return nil
}

func (am *AuthManager) RemoveSessionKey(clientID, sessionKey string) error {
	am.mu.Lock()
	defer am.mu.Unlock()

	client, exists := am.store.Clients[clientID]
	if !exists {
		return fmt.Errorf("client not found")
	}

	for i, key := range client.SessionKeys {
		if key == sessionKey {
			client.SessionKeys = append(client.SessionKeys[:i], client.SessionKeys[i+1:]...)
			if err := am.persistClientLocked(clientID); err != nil {
				logger.ErrorCF("native", "Failed to save store after removing session key", map[string]interface{}{
					"client_id":   clientID,
					"session_key": sessionKey,
					"error":       err.Error(),
				})
			}
			return nil
		}
	}

	return fmt.Errorf("session key not found")
}

func (am *AuthManager) ListClients() []*ClientInfo {
	am.mu.RLock()
	defer am.mu.RUnlock()

	clients := make([]*ClientInfo, 0, len(am.store.Clients))
	for _, client := range am.store.Clients {
		clients = append(clients, client.snapshot())
	}
	return clients
}

func (am *AuthManager) GetPendingPINs() []*PendingPIN {
	am.mu.RLock()
	defer am.mu.RUnlock()

	if am.repo != nil {
		pinRows, err := am.repo.ListPendingPINs(time.Now().UnixNano())
		if err != nil {
			logger.WarnCF("native", "GetPendingPINs: ListPendingPINs failed", map[string]interface{}{
				"error": err.Error(),
			})
			return []*PendingPIN{}
		}
		pins := make([]*PendingPIN, 0, len(pinRows))
		for pin, blob := range pinRows {
			var pending PendingPIN
			if err := json.Unmarshal([]byte(blob), &pending); err != nil {
				logger.WarnCF("native", fmt.Sprintf("GetPendingPINs: unmarshal PIN %s: %v", pin, err), nil)
				continue
			}
			pins = append(pins, &pending)
		}
		return pins
	}

	pins := make([]*PendingPIN, 0, len(am.store.PendingPINs))
	for _, pending := range am.store.PendingPINs {
		pins = append(pins, pending)
	}
	return pins
}
