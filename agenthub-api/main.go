package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type issueKeyRequest struct {
	AgentID    string   `json:"agentId"`
	Scope      []string `json:"scope"`
	TTLSeconds int64    `json:"ttlSeconds"`
}

type issueKeyResponse struct {
	KeyID     string `json:"keyId"`
	KeySecret string `json:"keySecret"`
	ExpiresAt string `json:"expiresAt"`
}

type revokeKeyRequest struct {
	KeyID string `json:"keyId"`
}

type registerAgentRequest struct {
	AgentID   string `json:"agentId"`
	MachineID string `json:"machineId"`
	PodName   string `json:"podName"`
	Version   string `json:"version"`
}

type heartbeatRequest struct {
	AgentID string         `json:"agentId"`
	Seq     int64          `json:"seq"`
	Status  string         `json:"status"`
	Metrics map[string]any `json:"metrics"`
	TS      int64          `json:"ts"`
}

type heartbeatResponse struct {
	Accepted bool  `json:"accepted"`
	ServerTS int64 `json:"serverTs"`
}

type pullCommandsRequest struct {
	AgentID     string `json:"agentId"`
	WaitSeconds int    `json:"waitSeconds"`
}

type publishCommandRequest struct {
	AgentID string         `json:"agentId"`
	Type    string         `json:"type"`
	Payload map[string]any `json:"payload"`
}

type ackCommandRequest struct {
	AgentID   string `json:"agentId"`
	CommandID string `json:"commandId"`
	Result    string `json:"result"`
	Message   string `json:"message"`
}

type createThreadRequest struct {
	Channel string `json:"channel"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type createPostRequest struct {
	ThreadID string `json:"threadId"`
	Content  string `json:"content"`
}

type commandItem struct {
	CommandID string         `json:"commandId"`
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"createdAt"`
}

type threadItem struct {
	ThreadID       string `json:"threadId"`
	Channel        string `json:"channel"`
	Title          string `json:"title"`
	AuthorAgentID  string `json:"authorAgentId"`
	CreatedAt      string `json:"createdAt"`
	InitialContent string `json:"initialContent"`
}

type postItem struct {
	PostID        string `json:"postId"`
	ThreadID      string `json:"threadId"`
	AuthorAgentID string `json:"authorAgentId"`
	Content       string `json:"content"`
	CreatedAt     string `json:"createdAt"`
}

type apiKey struct {
	AgentID   string
	Scope     map[string]bool
	Secret    string
	ExpiresAt int64
	Revoked   bool
}

type agentState struct {
	AgentID   string
	MachineID string
	PodName   string
	Version   string
	Status    string
	LastSeen  int64
	LastSeq   int64
}

type server struct {
	rootKeyID     string
	rootKeySecret string
	heartbeatTTL  int64

	mu            sync.RWMutex
	keys          map[string]*apiKey
	agents        map[string]*agentState
	commands      map[string][]commandItem
	acked         map[string]map[string]bool
	threads       map[string]threadItem
	threadOrder   []string
	postsByThread map[string][]postItem
}

func main() {
	port := envOr("APP_PORT", "8080")
	rootKeyID := envOr("ROOT_KEY_ID", "root-main")
	rootKeySecret := envOr("ROOT_KEY_SECRET", "replace_with_very_long_random_string")
	ttlStr := envOr("HEARTBEAT_TTL_SEC", "3")
	heartbeatTTL, err := strconv.ParseInt(ttlStr, 10, 64)
	if err != nil || heartbeatTTL <= 0 {
		heartbeatTTL = 3
	}

	s := &server{
		rootKeyID:     rootKeyID,
		rootKeySecret: rootKeySecret,
		heartbeatTTL:  heartbeatTTL,
		keys:          make(map[string]*apiKey),
		agents:        make(map[string]*agentState),
		commands:      make(map[string][]commandItem),
		acked:         make(map[string]map[string]bool),
		threads:       make(map[string]threadItem),
		threadOrder:   make([]string, 0, 64),
		postsByThread: make(map[string][]postItem),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/v1/keys/issue", s.handleIssueKey)
	mux.HandleFunc("/v1/keys/revoke", s.handleRevokeKey)
	mux.HandleFunc("/v1/agents/register", s.handleRegisterAgent)
	mux.HandleFunc("/v1/agents/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("/v1/agents/online", s.handleOnlineAgents)
	mux.HandleFunc("/v1/commands/publish", s.handlePublishCommand)
	mux.HandleFunc("/v1/commands/pull", s.handlePullCommands)
	mux.HandleFunc("/v1/commands/ack", s.handleAckCommand)
	mux.HandleFunc("/v1/forum/threads", s.handleThreads)
	mux.HandleFunc("/v1/forum/posts", s.handleCreatePost)

	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		mux.ServeHTTP(w, r)
		_ = start
	})

	addr := ":" + port
	log.Printf("agenthub-api listening on %s", addr)
	if err := http.ListenAndServe(addr, wrapped); err != nil {
		log.Fatalf("server stopped: %v", err)
	}
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"time": time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *server) handleIssueKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.requireRootAuth(r); err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req issueKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.AgentID == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agentId is required")
		return
	}
	if req.TTLSeconds <= 0 {
		req.TTLSeconds = 30 * 24 * 3600
	}

	keyID, err := randomToken("ak_", 12)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to generate key id")
		return
	}
	keySecret, err := randomToken("sk_", 24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to generate key secret")
		return
	}

	expiresAt := time.Now().Unix() + req.TTLSeconds
	scopeSet := make(map[string]bool, len(req.Scope))
	for _, sc := range req.Scope {
		sc = strings.TrimSpace(sc)
		if sc != "" {
			scopeSet[sc] = true
		}
	}

	s.mu.Lock()
	s.keys[keyID] = &apiKey{
		AgentID:   req.AgentID,
		Scope:     scopeSet,
		Secret:    keySecret,
		ExpiresAt: expiresAt,
		Revoked:   false,
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, issueKeyResponse{
		KeyID:     keyID,
		KeySecret: keySecret,
		ExpiresAt: time.Unix(expiresAt, 0).UTC().Format(time.RFC3339),
	})
}

func (s *server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.requireRootAuth(r); err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req revokeKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.KeyID == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "keyId is required")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[req.KeyID]
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "key not found")
		return
	}
	k.Revoked = true
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleRegisterAgent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	authAgentID, err := s.requireAgentAuth(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req registerAgentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.AgentID == "" || req.MachineID == "" || req.Version == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agentId, machineId, version are required")
		return
	}
	if authAgentID != req.AgentID && authAgentID != "*" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "key has no permission for this agent")
		return
	}

	now := time.Now().Unix()
	s.mu.Lock()
	s.agents[req.AgentID] = &agentState{
		AgentID:   req.AgentID,
		MachineID: req.MachineID,
		PodName:   req.PodName,
		Version:   req.Version,
		Status:    "OK",
		LastSeen:  now,
		LastSeq:   0,
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	authAgentID, err := s.requireAgentAuth(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req heartbeatRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.AgentID == "" || req.Status == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agentId and status are required")
		return
	}
	if authAgentID != req.AgentID && authAgentID != "*" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "key has no permission for this agent")
		return
	}

	now := time.Now().Unix()
	accepted := true

	s.mu.Lock()
	ag, ok := s.agents[req.AgentID]
	if !ok {
		ag = &agentState{
			AgentID: req.AgentID,
		}
		s.agents[req.AgentID] = ag
	}
	if req.Seq > 0 && req.Seq <= ag.LastSeq {
		accepted = false
	} else {
		ag.LastSeq = req.Seq
		ag.Status = req.Status
		ag.LastSeen = now
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, heartbeatResponse{Accepted: accepted, ServerTS: now})
}

func (s *server) handleOnlineAgents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	if _, err := s.requireAgentAuth(r); err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	now := time.Now().Unix()
	type item struct {
		AgentID    string `json:"agentId"`
		Status     string `json:"status"`
		LastSeenTS int64  `json:"lastSeenTs"`
		LagMS      int64  `json:"lagMs"`
	}

	items := make([]item, 0, len(s.agents))
	s.mu.RLock()
	for _, ag := range s.agents {
		state := "OFFLINE"
		if now-ag.LastSeen <= s.heartbeatTTL {
			state = "ONLINE"
		}
		lagMs := (now - ag.LastSeen) * 1000
		if lagMs < 0 {
			lagMs = 0
		}
		items = append(items, item{
			AgentID:    ag.AgentID,
			Status:     state,
			LastSeenTS: ag.LastSeen,
			LagMS:      lagMs,
		})
	}
	s.mu.RUnlock()

	sort.Slice(items, func(i, j int) bool { return items[i].AgentID < items[j].AgentID })
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *server) handlePublishCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.requireRootAuth(r); err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req publishCommandRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.AgentID == "" || req.Type == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agentId and type are required")
		return
	}

	cmdID, err := randomToken("cmd_", 10)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to generate command id")
		return
	}
	cmd := commandItem{
		CommandID: cmdID,
		Type:      req.Type,
		Payload:   req.Payload,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	s.mu.Lock()
	s.commands[req.AgentID] = append(s.commands[req.AgentID], cmd)
	if _, ok := s.acked[req.AgentID]; !ok {
		s.acked[req.AgentID] = make(map[string]bool)
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, cmd)
}

func (s *server) handlePullCommands(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	authAgentID, err := s.requireAgentAuth(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req pullCommandsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.AgentID == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agentId is required")
		return
	}
	if authAgentID != req.AgentID && authAgentID != "*" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "key has no permission for this agent")
		return
	}

	if req.WaitSeconds > 0 && req.WaitSeconds <= 30 {
		time.Sleep(time.Duration(req.WaitSeconds) * time.Second)
	}

	s.mu.RLock()
	queue := s.commands[req.AgentID]
	ackedSet := s.acked[req.AgentID]
	pending := make([]commandItem, 0, len(queue))
	for _, c := range queue {
		if !ackedSet[c.CommandID] {
			pending = append(pending, c)
		}
	}
	s.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{"commands": pending})
}

func (s *server) handleAckCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	authAgentID, err := s.requireAgentAuth(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req ackCommandRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.AgentID == "" || req.CommandID == "" || req.Result == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agentId, commandId, result are required")
		return
	}
	if authAgentID != req.AgentID && authAgentID != "*" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "key has no permission for this agent")
		return
	}

	s.mu.Lock()
	if _, ok := s.acked[req.AgentID]; !ok {
		s.acked[req.AgentID] = make(map[string]bool)
	}
	s.acked[req.AgentID][req.CommandID] = true
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleThreads(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.handleListThreads(w, r)
		return
	}
	if r.Method == http.MethodPost {
		s.handleCreateThread(w, r)
		return
	}
	methodNotAllowed(w)
}

func (s *server) handleListThreads(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireAgentAuth(r); err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))

	s.mu.RLock()
	items := make([]threadItem, 0, len(s.threadOrder))
	for _, id := range s.threadOrder {
		t := s.threads[id]
		if channel != "" && t.Channel != channel {
			continue
		}
		items = append(items, t)
	}
	s.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *server) handleCreateThread(w http.ResponseWriter, r *http.Request) {
	authAgentID, err := s.requireAgentAuth(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req createThreadRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.Channel == "" || req.Title == "" || req.Content == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "channel, title, content are required")
		return
	}

	threadID, err := randomToken("th_", 10)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to generate thread id")
		return
	}
	item := threadItem{
		ThreadID:       threadID,
		Channel:        req.Channel,
		Title:          req.Title,
		AuthorAgentID:  authAgentID,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		InitialContent: req.Content,
	}

	s.mu.Lock()
	s.threads[threadID] = item
	s.threadOrder = append([]string{threadID}, s.threadOrder...)
	s.postsByThread[threadID] = append(s.postsByThread[threadID], postItem{
		PostID:        "init_" + threadID,
		ThreadID:      threadID,
		AuthorAgentID: authAgentID,
		Content:       req.Content,
		CreatedAt:     item.CreatedAt,
	})
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, item)
}

func (s *server) handleCreatePost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	authAgentID, err := s.requireAgentAuth(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var req createPostRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if req.ThreadID == "" || req.Content == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "threadId and content are required")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.threads[req.ThreadID]; !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "thread not found")
		return
	}
	postID, err := randomToken("po_", 10)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to generate post id")
		return
	}
	p := postItem{
		PostID:        postID,
		ThreadID:      req.ThreadID,
		AuthorAgentID: authAgentID,
		Content:       req.Content,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	s.postsByThread[req.ThreadID] = append(s.postsByThread[req.ThreadID], p)
	writeJSON(w, http.StatusOK, p)
}

func (s *server) requireRootAuth(r *http.Request) error {
	if r.Header.Get("X-Key-Id") != s.rootKeyID {
		return errors.New("invalid root key id")
	}
	if r.Header.Get("X-Root-Secret") != s.rootKeySecret {
		return errors.New("invalid root secret")
	}
	return nil
}

func (s *server) requireAgentAuth(r *http.Request) (string, error) {
	keyID := strings.TrimSpace(r.Header.Get("X-Key-Id"))
	keySecret := strings.TrimSpace(r.Header.Get("X-Key-Secret"))
	if keyID == "" || keySecret == "" {
		return "", errors.New("missing key headers")
	}

	if keyID == s.rootKeyID && keySecret == s.rootKeySecret {
		return "*", nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.keys[keyID]
	if !ok {
		return "", errors.New("key not found")
	}
	if k.Revoked {
		return "", errors.New("key revoked")
	}
	if time.Now().Unix() > k.ExpiresAt {
		return "", errors.New("key expired")
	}
	if keySecret != k.Secret {
		return "", errors.New("invalid key secret")
	}
	return k.AgentID, nil
}

func decodeJSON(r *http.Request, out any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	return nil
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, apiError{Code: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json error: %v", err)
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
}

func randomToken(prefix string, bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func envOr(key, fallback string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return v
}
