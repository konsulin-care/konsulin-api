package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// magiclinkStore holds in-memory state for magic link deliveries.
// Each entry maps an inbox (the email local part) to a list of messages.
type magiclinkStore struct {
	mu        sync.RWMutex
	nextMsgID int
	inboxes   map[string][]magiclinkMessage // local part -> messages
}

type magiclinkMessage struct {
	ID         string
	SecondsAgo int
	Links      []string
}

var store = &magiclinkStore{
	nextMsgID: 1,
	inboxes:   make(map[string][]magiclinkMessage),
}

// storeMagiclink files one magic-link URL in the inbox of the email's local
// part, mirroring how Mailinator addresses public inboxes:
// "<local-part>@mailinator.com" -> inbox "<local-part>".
// Parameters: email is the recipient address; url is the magic-link URL.
func storeMagiclink(email, url string) {
	inbox := extractInbox(email)

	store.mu.Lock()
	msgID := fmt.Sprintf("msg_%d", store.nextMsgID)
	store.nextMsgID++
	store.inboxes[inbox] = append(store.inboxes[inbox], magiclinkMessage{
		ID:         msgID,
		SecondsAgo: 0,
		Links:      []string{url},
	})
	store.mu.Unlock()
}

// handleInboxListing returns all messages for the given inbox, shaped like the
// Mailinator public inbox API: {msgs: [{id, seconds_ago}]}.
func handleInboxListing(w http.ResponseWriter, r *http.Request) {
	inbox := r.PathValue("org")

	store.mu.RLock()
	msgs := store.inboxes[inbox]
	store.mu.RUnlock()

	type msgJSON struct {
		ID         string `json:"id"`
		SecondsAgo int    `json:"seconds_ago"`
	}
	out := make([]msgJSON, len(msgs))
	for i, m := range msgs {
		out[i] = msgJSON{ID: m.ID, SecondsAgo: m.SecondsAgo}
	}

	writeJSON(w, http.StatusOK, map[string]any{"msgs": out})
}

// handleMessageLinks returns the magic-link URLs for a given message ID.
func handleMessageLinks(w http.ResponseWriter, r *http.Request) {
	msgID := r.PathValue("id")

	store.mu.RLock()
	var links []string
	for _, msgs := range store.inboxes {
		for _, m := range msgs {
			if m.ID == msgID {
				links = m.Links
			}
		}
	}
	store.mu.RUnlock()

	if links == nil {
		links = []string{}
	}

	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}

// extractInbox derives the Mailinator public inbox from an email address by
// taking the local part — the substring before '@'.
// e.g. "user@mailinator.com" → "user"
func extractInbox(email string) string {
	atIdx := strings.IndexByte(email, '@')
	if atIdx < 0 {
		return email
	}
	return email[:atIdx]
}

// writeJSON encodes payload as JSON and writes it to w.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
