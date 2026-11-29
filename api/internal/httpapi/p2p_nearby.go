package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

type nearbyBrowserPeer struct {
	DeviceID  string    `json:"device_id"`
	Kind      string    `json:"kind"` // "web" | "desktop"
	Name      string    `json:"name"`
	OS        string    `json:"os"`
	Browser   string    `json:"browser"`
	KemPubB64 string    `json:"kem_pub_b64"`
	UserID    string    `json:"user_id"`
	UserName  string    `json:"user_name"`
	ClientIP  string    `json:"-"`
	SameWiFi  bool      `json:"same_wifi"`
	LastSeen  time.Time `json:"-"`
}

type nearbyBrowserOffer struct {
	OfferID      string    `json:"offer_id"`
	Mode         string    `json:"mode"` // "webrtc" | "relay"
	FromDeviceID string    `json:"from_device_id"`
	FromName     string    `json:"from_name"`
	ToDeviceID   string    `json:"to_device_id"`
	Code         string    `json:"code"`
	SessionID    string    `json:"session_id"`
	KemCtB64     string    `json:"kem_ct_b64"`
	FileName     string    `json:"file_name"`
	FileSize     int64     `json:"file_size"`
	CreatedAt    time.Time `json:"created_at"`
	// The people on either end: only they see or dismiss the offer.
	FromUserID string `json:"-"`
	ToUserID   string `json:"-"`
}

// relayBlobEntry is one uploaded relay blob. It belongs to its uploader;
// besides them, only the people the uploader has offered it to (a relay
// offer whose session_id is the blob's id) may download it.
type relayBlobEntry struct {
	ID         string
	Path       string
	UserID     string
	Size       int64 // bytes held, or reserved while the upload runs
	Pending    bool  // still uploading: not downloadable, not pruned
	Recipients map[string]bool
	CreatedAt  time.Time
}

// Limits of the nearby directory and the relay, all per API process.
const (
	nearbyMaxDevicesPerUser = 16
	nearbyMaxOffersPerUser  = 32
	relayMaxBlobBytes       = 512 << 20
	relayMaxUserBytes       = 1 << 30
	relayMaxUserBlobs       = 8
	relayMaxTotalBytes      = 8 << 30
	relayTTL                = 10 * time.Minute
)

type nearbyHub struct {
	mu     sync.Mutex
	peers  map[string]*nearbyBrowserPeer
	offers map[string]*nearbyBrowserOffer
	relays map[string]*relayBlobEntry
}

var globalNearbyHub = &nearbyHub{
	peers:  make(map[string]*nearbyBrowserPeer),
	offers: make(map[string]*nearbyBrowserOffer),
	relays: make(map[string]*relayBlobEntry),
}

func randOfferID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func isSafeRelayID(s string) bool {
	if len(s) < 6 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (n *nearbyHub) pruneLocked(now time.Time) {
	for id, p := range n.peers {
		if now.Sub(p.LastSeen) > 18*time.Second {
			delete(n.peers, id)
		}
	}
	for id, o := range n.offers {
		if now.Sub(o.CreatedAt) > 5*time.Minute {
			delete(n.offers, id)
		}
	}
	for id, r := range n.relays {
		if !r.Pending && now.Sub(r.CreatedAt) > relayTTL {
			_ = os.Remove(r.Path)
			delete(n.relays, id)
		}
	}
}

// relayUsageLocked is what one person's relay blobs hold (or have
// reserved), and what all blobs hold.
func (n *nearbyHub) relayUsageLocked(uid string) (userBytes int64, userBlobs int, totalBytes int64) {
	for _, r := range n.relays {
		totalBytes += r.Size
		if r.UserID == uid {
			userBytes += r.Size
			userBlobs++
		}
	}
	return
}

func nearbyTrim(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (h *Server) p2pNearbyHeartbeat(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 24*1024)
	var in struct {
		DeviceID  string `json:"device_id"`
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		OS        string `json:"os"`
		Browser   string `json:"browser"`
		KemPubB64 string `json:"kem_pub_b64"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	devID := strings.TrimSpace(in.DeviceID)
	if devID == "" || len(devID) > 96 {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	kind := strings.TrimSpace(in.Kind)
	if kind != "desktop" {
		kind = "web"
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Device"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	osName := strings.TrimSpace(in.OS)
	if len(osName) > 32 {
		osName = osName[:32]
	}
	browser := strings.TrimSpace(in.Browser)
	if len(browser) > 32 {
		browser = browser[:32]
	}
	kemPub := strings.TrimSpace(in.KemPubB64)
	if len(kemPub) > 4096 {
		kemPub = ""
	}

	ip := clientIP(r)
	uid := a.User.ID.String()
	uname := a.User.Name
	if uname == "" {
		uname = a.User.Email
	}
	now := time.Now()

	globalNearbyHub.mu.Lock()
	globalNearbyHub.pruneLocked(now)
	// A device id belongs to the person who registered it, for as long as it
	// is listed: another person can't take it over (and with it the offers
	// addressed to it).
	if cur, ok := globalNearbyHub.peers[devID]; ok && cur.UserID != uid {
		globalNearbyHub.mu.Unlock()
		h.fail(w, r, &core.Error{Code: core.ErrConflict, Msg: "this device id is registered by someone else"})
		return
	} else if !ok {
		mine := 0
		for _, p := range globalNearbyHub.peers {
			if p.UserID == uid {
				mine++
			}
		}
		if mine >= nearbyMaxDevicesPerUser {
			globalNearbyHub.mu.Unlock()
			h.fail(w, r, &core.Error{Code: core.ErrRateLimited, Msg: "too many nearby devices for this account"})
			return
		}
	}
	globalNearbyHub.peers[devID] = &nearbyBrowserPeer{
		DeviceID:  devID,
		Kind:      kind,
		Name:      name,
		OS:        osName,
		Browser:   browser,
		KemPubB64: kemPub,
		UserID:    uid,
		UserName:  uname,
		ClientIP:  ip,
		LastSeen:  now,
	}

	peersOut := make([]nearbyBrowserPeer, 0)
	for id, p := range globalNearbyHub.peers {
		if id == devID {
			continue
		}
		sameWiFi := ip != "" && p.ClientIP == ip
		sameUser := p.UserID == uid
		// Treat RFC1918 LAN clients talking directly to mac-mini as same-Wi-Fi with the same user's devices
		if !sameWiFi && sameUser && (isPrivateIPStr(ip) || isPrivateIPStr(p.ClientIP)) {
			sameWiFi = true
		}
		if !sameWiFi && !sameUser {
			continue
		}
		cp := *p
		cp.SameWiFi = sameWiFi
		peersOut = append(peersOut, cp)
	}
	sort.Slice(peersOut, func(i, j int) bool {
		if peersOut[i].SameWiFi != peersOut[j].SameWiFi {
			return peersOut[i].SameWiFi
		}
		if peersOut[i].Kind != peersOut[j].Kind {
			return peersOut[i].Kind == "desktop"
		}
		return peersOut[i].Name < peersOut[j].Name
	})

	offersOut := make([]nearbyBrowserOffer, 0)
	for _, o := range globalNearbyHub.offers {
		if o.ToDeviceID == devID && o.ToUserID == uid {
			offersOut = append(offersOut, *o)
		}
	}
	sort.Slice(offersOut, func(i, j int) bool {
		return offersOut[i].CreatedAt.After(offersOut[j].CreatedAt)
	})
	globalNearbyHub.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"self_id": devID,
		"peers":   peersOut,
		"offers":  offersOut,
	})
}

func isPrivateIPStr(ip string) bool {
	return strings.HasPrefix(ip, "192.168.") || strings.HasPrefix(ip, "10.") || strings.HasPrefix(ip, "127.") || strings.HasPrefix(ip, "172.16.") || strings.HasPrefix(ip, "172.17.") || strings.HasPrefix(ip, "172.18.") || strings.HasPrefix(ip, "172.19.") || strings.HasPrefix(ip, "172.2") || strings.HasPrefix(ip, "172.30.") || strings.HasPrefix(ip, "172.31.")
}

func (h *Server) p2pNearbyOffer(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 24*1024)
	var in struct {
		Mode         string `json:"mode"`
		FromDeviceID string `json:"from_device_id"`
		FromName     string `json:"from_name"`
		ToDeviceID   string `json:"to_device_id"`
		Code         string `json:"code"`
		SessionID    string `json:"session_id"`
		KemCtB64     string `json:"kem_ct_b64"`
		FileName     string `json:"file_name"`
		FileSize     int64  `json:"file_size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	toID := strings.TrimSpace(in.ToDeviceID)
	code := strings.TrimSpace(in.Code)
	if toID == "" || (code == "" && strings.TrimSpace(in.SessionID) == "") {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	mode := strings.TrimSpace(in.Mode)
	if mode != "relay" {
		mode = "webrtc"
	}
	ip := clientIP(r)
	uid := a.User.ID.String()

	globalNearbyHub.mu.Lock()
	defer globalNearbyHub.mu.Unlock()
	globalNearbyHub.pruneLocked(time.Now())
	target, ok := globalNearbyHub.peers[toID]
	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	if target.UserID != uid && (ip == "" || target.ClientIP != ip) {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	fromDev := strings.TrimSpace(in.FromDeviceID)
	if from, ok := globalNearbyHub.peers[fromDev]; ok && from.UserID != uid {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "from_device_id is someone else's device"})
		return
	}
	pending := 0
	for _, o := range globalNearbyHub.offers {
		if o.FromUserID == uid {
			pending++
		}
	}
	if pending >= nearbyMaxOffersPerUser {
		h.fail(w, r, &core.Error{Code: core.ErrRateLimited, Msg: "too many pending nearby offers"})
		return
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if len(fromDev) > 96 || len(code) > 128 || len(sessionID) > 128 || len(in.KemCtB64) > 8192 {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "offer field too long"})
		return
	}
	oid := randOfferID()
	fromName := nearbyTrim(in.FromName, 80)
	if fromName == "" {
		fromName = "Nearby Device"
	}
	fname := nearbyTrim(in.FileName, 255)
	if fname == "" {
		fname = "file"
	}
	offer := &nearbyBrowserOffer{
		OfferID:      oid,
		Mode:         mode,
		FromDeviceID: fromDev,
		FromName:     fromName,
		ToDeviceID:   toID,
		Code:         code,
		SessionID:    sessionID,
		KemCtB64:     strings.TrimSpace(in.KemCtB64),
		FileName:     fname,
		FileSize:     in.FileSize,
		CreatedAt:    time.Now(),
		FromUserID:   uid,
		ToUserID:     target.UserID,
	}
	globalNearbyHub.offers[oid] = offer
	// A relay offer hands the sender's relay blob to the recipient.
	if mode == "relay" && sessionID != "" {
		if rb, ok := globalNearbyHub.relays[sessionID]; ok && rb.UserID == uid {
			rb.Recipients[target.UserID] = true
		}
	}
	writeJSON(w, http.StatusOK, offer)
}

func (h *Server) p2pNearbyDismiss(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in struct {
		OfferID  string `json:"offer_id"`
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	uid := a.User.ID.String()
	globalNearbyHub.mu.Lock()
	// Only the sender or the recipient may dismiss an offer; with device_id,
	// only an offer addressed to that device.
	if o, ok := globalNearbyHub.offers[in.OfferID]; ok && (o.FromUserID == uid || o.ToUserID == uid) {
		if in.DeviceID == "" || o.ToDeviceID == in.DeviceID {
			delete(globalNearbyHub.offers, in.OfferID)
		}
	}
	globalNearbyHub.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// p2pRelayUpload stores an opaque X-Wing PQ encrypted stream temporarily for
// Desktop <-> Browser transfers. A relay id belongs to whoever uploaded to it
// first; each blob is capped, and so is what one person (and the process)
// holds at once.
func (h *Server) p2pRelayUpload(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if !isSafeRelayID(id) {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	uid := a.User.ID.String()
	tooBig := &core.Error{Code: core.ErrQuota, Msg: "relay upload is over the size or quota limit"}

	hub := globalNearbyHub
	hub.mu.Lock()
	hub.pruneLocked(time.Now())
	var replaced *relayBlobEntry
	if cur, ok := hub.relays[id]; ok {
		if cur.UserID != uid || cur.Pending {
			hub.mu.Unlock()
			h.fail(w, r, &core.Error{Code: core.ErrConflict, Msg: "this relay id is in use"})
			return
		}
		replaced = cur // the uploader sending it again
	}
	userBytes, userBlobs, totalBytes := hub.relayUsageLocked(uid)
	if replaced != nil {
		userBytes -= replaced.Size
		userBlobs--
		totalBytes -= replaced.Size
	}
	limit := int64(relayMaxBlobBytes)
	limit = min(limit, relayMaxUserBytes-userBytes, relayMaxTotalBytes-totalBytes)
	if userBlobs >= relayMaxUserBlobs || limit <= 0 || (r.ContentLength > 0 && r.ContentLength > limit) {
		hub.mu.Unlock()
		h.fail(w, r, tooBig)
		return
	}
	// Reserve the room the upload may use until it is done.
	entry := &relayBlobEntry{ID: id, UserID: uid, Size: limit, Pending: true, Recipients: map[string]bool{}, CreatedAt: time.Now()}
	if replaced != nil {
		entry.Recipients = replaced.Recipients
		_ = os.Remove(replaced.Path)
	}
	hub.relays[id] = entry
	hub.mu.Unlock()

	release := func() {
		hub.mu.Lock()
		if hub.relays[id] == entry {
			delete(hub.relays, id)
		}
		hub.mu.Unlock()
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	f, err := os.CreateTemp("", "pock-pq-relay-*.enc")
	if err != nil {
		release()
		h.fail(w, r, err)
		return
	}
	tmpPath := f.Name()
	n, cpErr := io.Copy(f, r.Body)
	clErr := f.Close()
	if cpErr != nil || clErr != nil {
		_ = os.Remove(tmpPath)
		release()
		var mbe *http.MaxBytesError
		switch {
		case errors.As(cpErr, &mbe):
			h.fail(w, r, tooBig)
		case cpErr != nil:
			h.fail(w, r, cpErr)
		default:
			h.fail(w, r, clErr)
		}
		return
	}

	hub.mu.Lock()
	if hub.relays[id] != entry {
		hub.mu.Unlock()
		_ = os.Remove(tmpPath)
		h.fail(w, r, &core.Error{Code: core.ErrConflict, Msg: "this relay id is in use"})
		return
	}
	entry.Path, entry.Size, entry.Pending, entry.CreatedAt = tmpPath, n, false, time.Now()
	// An offer already made for this id (offer before upload) counts too.
	for _, o := range hub.offers {
		if o.Mode == "relay" && o.SessionID == id && o.FromUserID == uid {
			entry.Recipients[o.ToUserID] = true
		}
	}
	hub.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"id": id, "bytes": n})
}

// p2pRelayDownload streams the opaque X-Wing PQ encrypted payload to its
// uploader or a recipient of the uploader's relay offer, and deletes it.
func (h *Server) p2pRelayDownload(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if !isSafeRelayID(id) {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	uid := a.User.ID.String()

	globalNearbyHub.mu.Lock()
	globalNearbyHub.pruneLocked(time.Now())
	entry, ok := globalNearbyHub.relays[id]
	if ok && entry.Pending {
		ok = false
	}
	if ok {
		if entry.UserID != uid && !entry.Recipients[uid] {
			globalNearbyHub.mu.Unlock()
			h.fail(w, r, core.ErrForbidden)
			return
		}
		delete(globalNearbyHub.relays, id)
	}
	globalNearbyHub.mu.Unlock()

	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	defer os.Remove(entry.Path)

	f, err := os.Open(entry.Path)
	if err != nil {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
