package httpapi

import (
	"strings"
	"sync"
	"time"
)

// signInThrottle counts failed password attempts, per account and per client
// address, in a fixed window. Past the limit every attempt for that account
// (or from that address) is refused with 429 before the password is checked,
// right or wrong, so guessing stops being informative. An unknown username
// counts the same as a known one: the answers don't tell them apart.
type signInThrottle struct {
	mu    sync.Mutex
	start time.Time
	fails map[string]int
}

const (
	signInWindow          = 15 * time.Minute
	signInFailsPerAccount = 10
	signInFailsPerAddress = 50
)

func signInAccountKey(id string) string { return "acct:" + strings.ToLower(strings.TrimSpace(id)) }
func signInAddressKey(ip string) string { return "ip:" + ip }

func (t *signInThrottle) roll() {
	if t.fails == nil || time.Since(t.start) > signInWindow {
		t.start, t.fails = time.Now(), map[string]int{}
	}
}

func signInLimit(key string) int {
	if strings.HasPrefix(key, "ip:") {
		return signInFailsPerAddress
	}
	return signInFailsPerAccount
}

// blocked: any key has used up its failures for this window.
func (t *signInThrottle) blocked(keys ...string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.roll()
	for _, k := range keys {
		if t.fails[k] >= signInLimit(k) {
			return true
		}
	}
	return false
}

func (t *signInThrottle) fail(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.roll()
	for _, k := range keys {
		t.fails[k]++
	}
}

func (t *signInThrottle) succeed(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.roll()
	delete(t.fails, key)
}
