//go:build js

package core

import (
	"net/http"
	"time"
)

func processExited(_ int) bool { return false }

func webhookClient(_ WebhookPolicy) *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
