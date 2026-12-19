package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gf-lt/config"
	"gf-lt/models"
	"gf-lt/rag"
	"gf-lt/storage"
	"gf-lt/tools"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rivo/tview"
)

var (
	httpClient     = &http.Client{}
	configPath     string // resolved in init(), reused as -config flag default
	cfg            *config.Config
	logger         *slog.Logger
	logLevel       = new(slog.LevelVar)
	ctx, cancel    = context.WithCancel(context.Background())
	activeChatName string
	chatRoundChan  = make(chan *models.ChatRoundReq, 1)
	chunkChan      = make(chan string, 10)
	streamDone     = make(chan bool, 1)
	chatBody       *models.ChatBody
	store          storage.FullRepo
	defaultStarter = []models.RoleMsg{}
	interruptResp  atomic.Bool
	// inFlightReq aborts the HTTP request that is currently streaming, so F6 can
	// also break out of the wait for the first byte (httpClient.Do blocks there,
	// and nothing in the read loop is running to notice interruptResp).
	inFlightReq            atomic.Pointer[inFlightRequest]
	ragger                 *rag.RAG
	chunkParser            ChunkParser
	imagePathRe            = regexp.MustCompile(`\[image: ([^\]]+)\]`)
	originalImagePathRe    = regexp.MustCompile(`(?:Image(?: saved to)?: )([^\s\[]+)`)
	lastToolCall           *models.FuncCall
	lastCompletedToolCalls []models.ToolCall
	lastRespStats          *models.ResponseStats
	// toolLoopGuard tracks consecutive identical tool batches across rounds.
	toolLoopGuard toolLoopGuardState
	// lastRoundEnd is the wall time of the most recent completed round (unix
	// nanos, 0 = no round yet). The proactive nudge waits MinIdle after this.
	lastRoundEnd  atomic.Int64
	outputHandler OutputHandler
	cliPrevOutput string
	cliRespDone   chan bool
)

type OutputHandler interface {
	Write(p string)
	Writef(format string, args ...interface{})
	ScrollToEnd()
}

type TUIOutputHandler struct {
	tv *tview.TextView
}

func (h *TUIOutputHandler) Write(p string) {
	fmt.Fprint(h.tv, p)
}

func (h *TUIOutputHandler) Writef(format string, args ...interface{}) {
	fmt.Fprintf(h.tv, format, args...)
}

func (h *TUIOutputHandler) ScrollToEnd() {
	h.tv.ScrollToEnd()
}

type CLIOutputHandler struct{}

func (h *CLIOutputHandler) Write(p string) {
	fmt.Print(p)
}

func (h *CLIOutputHandler) Writef(format string, args ...interface{}) {
	fmt.Printf(format, args...)
}

func (h *CLIOutputHandler) ScrollToEnd() {
}

type SilentOutputHandler struct{}

func (h *SilentOutputHandler) Write(p string)                            {}
func (h *SilentOutputHandler) Writef(format string, args ...interface{}) {}
func (h *SilentOutputHandler) ScrollToEnd()                              {}

// outputCLIJSON prints the last exchange as JSON to stdout.
// Must be called after cliRespDone is signaled (end of one-shot round).
func outputCLIJSON() {
	if !cfg.CLIMode || cfg.OutputFormat != "json" {
		return
	}
	// Collect tool calls and their results from the full conversation
	var toolCalls []map[string]any
	for i := 0; i < len(chatBody.Messages); i++ {
		msg := chatBody.Messages[i]
		if msg.Role == cfg.AssistantRole || msg.Role == "assistant" {
			if msg.ToolCall != nil {
				tc := msg.ToolCall
				entry := map[string]any{
					"name": tc.FuncCall.Name,
					"args": tc.FuncCall.Args,
				}
				for j := i + 1; j < len(chatBody.Messages); j++ {
					if chatBody.Messages[j].ToolCallID == tc.ID {
						entry["result"] = chatBody.Messages[j].GetText()
						break
					}
				}
				toolCalls = append(toolCalls, entry)
			}
			for _, tc := range msg.ToolCalls {
				entry := map[string]any{
					"name": tc.FuncCall.Name,
					"args": tc.FuncCall.Args,
				}
				for j := i + 1; j < len(chatBody.Messages); j++ {
					if chatBody.Messages[j].ToolCallID == tc.ID {
						entry["result"] = chatBody.Messages[j].GetText()
						break
					}
				}
				toolCalls = append(toolCalls, entry)
			}
		}
	}
	// Find the last assistant message for the final content
	var content string
	var stats *models.ResponseStats
	for i := len(chatBody.Messages) - 1; i >= 0; i-- {
		msg := chatBody.Messages[i]
		if msg.Role == cfg.AssistantRole || msg.Role == "assistant" {
			content = msg.GetText()
			stats = msg.Stats
			break
		}
	}
	result := map[string]any{
		"content": content,
		"model":   chatBody.Model,
	}
	if len(toolCalls) > 0 {
		result["tool_calls"] = toolCalls
	}
	if stats != nil {
		result["tokens"] = map[string]int{
			"prompt":     stats.Tokens,
			"completion": stats.Tokens, // approximate — same as total for now
		}
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	os.Stdout.Write(data)
	os.Stdout.Write([]byte("\n"))
}

var (
	basicCard = &models.CharCard{
		ID:        models.ComputeCardID("assistant", "basic_sys"),
		SysPrompt: models.BasicSysMsg,
		FirstMsg:  models.DefaultFirstMsg,
		Role:      "assistant",
		FilePath:  "basic_sys",
	}
	sysMap               = map[string]*models.CharCard{}
	roleToID             = map[string]string{}
	currentCardID        string
	modelHasVision       bool
	windowToolsAvailable bool
	// tooler               *tools.Tools
	//
	orator          Orator
	asr             STT
	localModelsMu   sync.RWMutex
	defaultLCPProps = map[string]float32{
		"temperature":    0.8,
		"dry_multiplier": 0.0,
		"min_p":          0.05,
		"n_predict":      -1.0,
	}
	ORFreeModels = []string{
		"google/gemini-2.0-flash-exp:free",
		"deepseek/deepseek-chat-v3-0324:free",
		"mistralai/mistral-small-3.2-24b-instruct:free",
		"qwen/qwen3-14b:free",
		"google/gemma-3-27b-it:free",
		"meta-llama/llama-3.3-70b-instruct:free",
	}
	LocalModels      = []string{}
	OpenCodeGoModels = []string{}
	localModelsData  *models.LCPModels
	orModelsData     *models.ORModels
)

// parseKnownToTag extracts known_to list from content using configured tag.
// The tag is written as `@Alice,Bob@`. A match only counts as a tag when every
// comma-separated item is a single bare name: normal prose contains an `@` of
// its own (emails, code, inline paths) and a lazy `(.*?)@` grabbed everything
// between the first two at-signs, which turned any text that quoted `@` into a
// garbage known_to list and could poison the message role on send.
func parseKnownToTag(content string) []string {
	if cfg == nil || !cfg.CharSpecificContextEnabled {
		return nil
	}
	tag := cfg.CharSpecificContextTag
	if tag == "" {
		tag = "@"
	}
	// Pattern: tag + list + "@"
	pattern := regexp.QuoteMeta(tag) + `(.*?)@`
	re := regexp.MustCompile(pattern)
	matches := re.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return nil
	}
	validRoles := knownChatRoles()
	// Only enforce the role list when the current chat's card actually names
	// some characters (tests and some custom cards leave Characters empty).
	var knownCard bool
	if chat, ok := chatMap[activeChatName]; ok {
		if card, ok := sysMap[chat.Agent]; ok && len(card.Characters) > 0 {
			knownCard = true
		}
	}
	// There may be multiple tags; we combine all.
	var knownTo []string
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		list := strings.TrimSpace(match[1])
		if list == "" {
			continue
		}
		var items []string
		valid := true
		for _, p := range strings.Split(list, ",") {
			p = strings.TrimSpace(p)
			if p == "" || len(p) > 64 || !validRoleName(p) {
				valid = false
				break
			}
			if knownCard && len(validRoles) > 0 && !validRoles[p] {
				valid = false
				break
			}
			items = append(items, p)
		}
		if !valid {
			continue
		}
		knownTo = append(knownTo, items...)
	}
	if len(knownTo) == 0 {
		return nil
	}
	return knownTo
}

func validRoleName(name string) bool {
	if name == "" {
		return false
	}
	// A role is a bare identifier: letters/digits plus _ or -. Anything with
	// whitespace or punctuation is prose that happened to sit between two
	// at-signs in a message, not a known_to list.
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			continue
		default:
			return false
		}
	}
	return true
}

// knownChatRoles returns the set of roles this chat can actually address: the
// API roles plus the configured character card's characters. A tag naming a
// word that is not a role is prose, not a private-message marker.
func knownChatRoles() map[string]bool {
	roles := map[string]bool{"system": true, "user": true, "assistant": true, "tool": true}
	if cfg != nil {
		for _, r := range []string{cfg.UserRole, cfg.AssistantRole, cfg.ToolRole, cfg.WriteNextMsgAs} {
			if r != "" {
				roles[r] = true
			}
		}
	}
	chat, ok := chatMap[activeChatName]
	if !ok {
		return roles
	}
	card, ok := sysMap[chat.Agent]
	if !ok {
		return roles
	}
	for _, name := range card.Characters {
		if name != "" {
			roles[name] = true
		}
	}
	return roles
}

// processMessageTag processes a message for known_to tag and sets KnownTo field.
// It also ensures the sender's role is included in KnownTo.
// If KnownTo already set (e.g., from DB), preserves it unless new tag found.
func processMessageTag(msg *models.RoleMsg) *models.RoleMsg {
	if cfg == nil || !cfg.CharSpecificContextEnabled {
		return msg
	}
	// If KnownTo already set, assume tag already processed (content cleaned).
	// However, we still check for new tags (maybe added later).
	knownTo := parseKnownToTag(msg.GetText())
	// If tag found, replace KnownTo with new list (merge with existing?)
	// For simplicity, if knownTo is not nil, replace.
	if knownTo == nil {
		return msg
	}
	msg.KnownTo = knownTo
	if msg.Role == "" {
		return msg
	}
	if !slices.Contains(msg.KnownTo, msg.Role) {
		msg.KnownTo = append(msg.KnownTo, msg.Role)
	}
	return msg
}

// filterMessagesForCharacter returns messages visible to the specified character.
// If CharSpecificContextEnabled is false, returns all messages.
func filterMessagesForCharacter(messages []models.RoleMsg, character string) []models.RoleMsg {
	if strings.Contains(cfg.CurrentAPI, "chat") {
		return messages
	}
	if cfg == nil || !cfg.CharSpecificContextEnabled || character == "" {
		return messages
	}
	if character == "system" { // system sees every message
		return messages
	}
	filtered := make([]models.RoleMsg, 0, len(messages))
	for i := range messages {
		// If KnownTo is nil or empty, message is visible to all
		// system msg cannot be filtered
		if len(messages[i].KnownTo) == 0 || messages[i].Role == "system" {
			filtered = append(filtered, messages[i])
			continue
		}
		if slices.Contains(messages[i].KnownTo, character) {
			// Check if character is in KnownTo lis
			filtered = append(filtered, messages[i])
		}
	}
	return filtered
}

func consolidateAssistantMessages(messages []models.RoleMsg) []models.RoleMsg {
	if len(messages) == 0 {
		return messages
	}
	result := make([]models.RoleMsg, 0, len(messages))
	for i := range messages {
		// Non-assistant messages are appended as-is
		if messages[i].Role != cfg.AssistantRole {
			result = append(result, messages[i])
			continue
		}
		// Assistant message: start a new block or merge with the last one
		if len(result) == 0 || result[len(result)-1].Role != cfg.AssistantRole {
			// First assistant in a block: append a copy (avoid mutating input)
			result = append(result, messages[i].Copy())
			continue
		}
		// Merge with the last assistant message
		last := &result[len(result)-1]
		// If either message has structured content, unify to ContentParts
		if last.IsContentParts() || messages[i].IsContentParts() {
			// Convert last to ContentParts if needed, preserving ToolCallID
			if !last.IsContentParts() {
				toolCallID := last.ToolCallID
				*last = models.NewMultimodalMsg(last.Role, []interface{}{
					models.TextContentPart{Type: "text", Text: last.Content},
				})
				last.ToolCallID = toolCallID
			}
			// Add current message's content to last
			if messages[i].IsContentParts() {
				last.ContentParts = append(last.ContentParts, messages[i].GetContentParts()...)
			} else if messages[i].Content != "" {
				last.AddTextPart(messages[i].Content)
			}
		} else {
			// Both simple strings: concatenate with newline
			if last.Content != "" && messages[i].Content != "" {
				last.Content += "\n" + messages[i].Content
			} else if messages[i].Content != "" {
				last.Content = messages[i].Content
			}
			// ToolCallID is already preserved in last
		}
	}
	return result
}

// sanitizeToolMessagesForAPI makes the message history acceptable to
// OpenAI-compatible chat APIs (OpenRouter, OpenAI, DeepSeek).
//
// Those APIs reject a request with:
//
//	"messages[N]: tool messages must include a non-empty string tool_call_id"
//
// We produce "tool" messages from several places that have no matching
// assistant tool_calls entry (shell commands, /roll results, summaries, agent
// output). Such messages are demoted to "user" role, which is the accepted way
// of passing raw output back to the model. Assistant tool_calls that lack an id
// get a generated one so the pairing stays valid.
func sanitizeToolMessagesForAPI(messages []models.RoleMsg) []models.RoleMsg {
	if len(messages) == 0 {
		return messages
	}
	// Collect every tool call id announced by an assistant message.
	known := make(map[string]bool, len(messages))
	for i := range messages {
		// A tool call only counts as announced by a valid assistant message
		// with a clean role: if an earlier tag/popup bug corrupted a role,
		// the following tool result was left unpaired and the API rejected
		// the whole request with a 400.
		for _, tc := range messages[i].ToolCalls {
			if tc.ID != "" && isValidChatRole(messages[i].Role) {
				known[tc.ID] = true
			}
		}
		if messages[i].ToolCall != nil && messages[i].ToolCall.ID != "" && isValidChatRole(messages[i].Role) {
			known[messages[i].ToolCall.ID] = true
		}
	}
	out := make([]models.RoleMsg, 0, len(messages))
	for i := range messages {
		m := messages[i]
		if !isValidChatRole(m.Role) {
			logger.Warn("sanitizing message with invalid role", "role", m.Role)
			m.Role = "user"
		}
		// Make sure assistant tool calls always carry an id.
		if len(m.ToolCalls) > 0 {
			for j := range m.ToolCalls {
				if m.ToolCalls[j].ID == "" {
					m.ToolCalls[j].ID = fmt.Sprintf("call_%d_%d", time.Now().UnixMilli(), j)
				}
			}
		}
		if m.Role == "tool" && (m.ToolCallID == "" || !known[m.ToolCallID]) {
			// Proactive time stamps are environment notices, not tool results:
			// llama.cpp accepts the bare tool role (its template renders it as
			// a "[tool]: ..." line) and the role is exactly what we want the
			// model to see. OpenAI-compatible SaaS APIs reject unpaired tool
			// messages, so they get the ordinary demotion below.
			if isTimeStampMessage(&m) && isLocalLlamacpp() {
				out = append(out, m)
				continue
			}
			// Orphan tool result: no assistant tool_call to answer.
			m.Role = "user"
			m.ToolCallID = ""
		}
		out = append(out, m)
	}
	return out
}

// isValidChatRole reports whether role is one the chat API accepts. Custom
// cards may add character roles, but they must be bare single-word names:
// a tag split (e.g. from a known_to parse over prose containing @) can leave
// a role like '")`. An `' and the next request fails with a 400.
func isValidChatRole(role string) bool {
	if role == "" {
		return false
	}
	if role == "system" || role == "user" || role == "assistant" || role == "tool" || role == cfg.AssistantRole || role == cfg.ToolRole || role == cfg.UserRole {
		return true
	}
	for _, r := range role {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			continue
		default:
			return false
		}
	}
	return true
}

// GetLogLevel returns the current log level as a string
func GetLogLevel() string {
	level := logLevel.Level()
	switch level {
	case slog.LevelDebug:
		return "Debug"
	case slog.LevelInfo:
		return "Info"
	case slog.LevelWarn:
		return "Warn"
	default:
		// For any other values, return "Info" as default
		return "Info"
	}
}

func createClient(connectTimeout time.Duration) *http.Client {
	// Custom transport with connection timeout
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// Create a dialer with connection timeout
			dialer := &net.Dialer{
				Timeout:   connectTimeout,
				KeepAlive: 30 * time.Second, // Optional
			}
			return dialer.DialContext(ctx, network, addr)
		},
		// Other transport settings (optional)
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: connectTimeout,
	}
	// Client with no overall timeout (or set to streaming-safe duration)
	return &http.Client{
		Transport: transport,
		Timeout:   0, // No overall timeout (for streaming)
	}
}

func warmUpModel() {
	if !isLocalLlamacpp() {
		return
	}
	// Check if model is already loaded
	loaded, err := isModelLoaded(chatBody.Model)
	if err != nil {
		logger.Debug("failed to check model status", "model", chatBody.Model, "error", err)
		// Continue with warmup attempt anyway
	}
	if loaded {
		showToast("model already loaded", "Model "+chatBody.Model+" is already loaded.")
		return
	}
	go func() {
		var data []byte
		var err error
		switch {
		case strings.HasSuffix(cfg.CurrentAPI, "/completion"):
			// Old completion endpoint
			req := models.NewLCPReq(".", chatBody.Model, nil, map[string]float32{
				"temperature":    0.8,
				"dry_multiplier": 0.0,
				"min_p":          0.05,
				"n_predict":      0,
			}, []string{})
			req.Stream = false
			data, err = json.Marshal(req)
		case strings.Contains(cfg.CurrentAPI, "/v1/chat/completions"):
			// OpenAI-compatible chat endpoint
			req := models.OpenAIReq{
				ChatBody: &models.ChatBody{
					Model: chatBody.Model,
					Messages: []models.RoleMsg{
						{Role: "system", Content: "."},
					},
					Stream: false,
				},
				Tools: nil,
			}
			data, err = json.Marshal(req)
		default:
			// Unknown local endpoint, skip
			return
		}
		if err != nil {
			logger.Debug("failed to marshal warmup request", "error", err)
			return
		}
		resp, err := httpClient.Post(cfg.CurrentAPI, "application/json", bytes.NewReader(data))
		if err != nil {
			logger.Debug("warmup request failed", "error", err)
			return
		}
		resp.Body.Close()
		// Start monitoring for model load completion
		monitorModelLoad(chatBody.Model)
	}()
}

// unloadModelForVRAM unloads the currently loaded model from the llama.cpp server
// via POST /models/unload to free VRAM for external GPU-intensive tools.
// Returns the unloaded model ID (or "" on failure), so the caller can reload it later.
func unloadModelForVRAM() string {
	logger.Debug("unloadModelForVRAM: called", "isLocal", isLocalLlamacpp(), "modelManagement", cfg.ModelManagement != nil)
	if !isLocalLlamacpp() || cfg.ModelManagement == nil || len(cfg.ModelManagement.VRAMFreeServers) == 0 {
		return ""
	}
	models, err := fetchLCPModelsWithStatus()
	if err != nil {
		logger.Warn("unloadModelForVRAM: failed to fetch model status", "error", err)
		return ""
	}
	var loadedModel string
	for _, m := range models.Data {
		if m.Status.Value == "loaded" {
			loadedModel = m.ID
			break
		}
	}
	if loadedModel == "" {
		logger.Debug("unloadModelForVRAM: no model currently loaded")
		return ""
	}
	logger.Info("unloading model to free VRAM", "model", loadedModel)
	showToast("freeing VRAM", "Unloading "+loadedModel)
	body, _ := json.Marshal(map[string]string{"model": loadedModel})
	resp, err := httpClient.Post(unloadModelURL(), "application/json", bytes.NewReader(body))
	if err != nil {
		logger.Error("unloadModelForVRAM: request failed", "error", err)
		return ""
	}
	resp.Body.Close()
	if err := pollUntilModelStatus(loadedModel, false); err != nil {
		logger.Error("unloadModelForVRAM: timeout", "model", loadedModel, "error", err)
		return ""
	}
	return loadedModel
}

// reloadModel loads the given model by sending a dummy request and blocks until it's ready.
func reloadModel(modelID string) {
	if modelID == "" || !isLocalLlamacpp() {
		return
	}
	logger.Info("reloading model", "model", modelID)
	showToast("reloading model", "Loading "+modelID)
	if err := loadModel(modelID); err != nil {
		logger.Error("reloadModel: failed", "model", modelID, "error", err)
		showToast("model reload failed", "Failed to load "+modelID)
		return
	}
	refreshChatDisplay()
	showToast("model reloaded", "Model "+modelID+" is ready")
}

// loadModel sends a dummy request to trigger model loading and blocks until ready.
func loadModel(modelID string) error {
	var data []byte
	var err error
	switch {
	case strings.HasSuffix(cfg.CurrentAPI, "/completion"):
		req := models.NewLCPReq(".", modelID, nil, map[string]float32{
			"temperature":    0.8,
			"dry_multiplier": 0.0,
			"min_p":          0.05,
			"n_predict":      0,
		}, []string{})
		req.Stream = false
		data, err = json.Marshal(req)
	case strings.Contains(cfg.CurrentAPI, "/v1/chat/completions"):
		req := models.OpenAIReq{
			ChatBody: &models.ChatBody{
				Model: modelID,
				Messages: []models.RoleMsg{
					{Role: "system", Content: "."},
				},
				Stream: false,
			},
			Tools: nil,
		}
		data, err = json.Marshal(req)
	default:
		return fmt.Errorf("loadModel: unknown API endpoint: %s", cfg.CurrentAPI)
	}
	if err != nil {
		return fmt.Errorf("loadModel: failed to marshal request: %w", err)
	}
	resp, err := httpClient.Post(cfg.CurrentAPI, "application/json", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("loadModel: request failed: %w", err)
	}
	resp.Body.Close()
	return pollUntilModelStatus(modelID, true)
}

// unloadModelURL derives the /models/unload endpoint URL from the configured FetchModelNameAPI.
func unloadModelURL() string {
	u := strings.TrimSuffix(cfg.FetchModelNameAPI, "/")
	u = strings.TrimSuffix(u, "/v1/models")
	u = strings.TrimSuffix(u, "/models")
	return u + "/models/unload"
}

// pollUntilModelStatus polls isModelLoaded until the model reaches the desired state,
// with a 2-minute timeout and 500ms interval.
func pollUntilModelStatus(modelID string, wantLoaded bool) error {
	timeout := time.After(2 * time.Minute)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-timeout:
			state := "loaded"
			if !wantLoaded {
				state = "unloaded"
			}
			return fmt.Errorf("timed out waiting for model %q to be %s", modelID, state)
		case <-ticker.C:
			loaded, err := isModelLoaded(modelID)
			if err != nil {
				logger.Debug("pollUntilModelStatus: check error", "model", modelID, "error", err)
				continue
			}
			if loaded == wantLoaded {
				return nil
			}
		}
	}
}

// nolint
func fetchDSBalance() *models.DSBalance {
	url := "https://api.deepseek.com/user/balance"
	method := "GET"
	// nolint
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		logger.Warn("failed to create request", "error", err)
		return nil
	}
	req.Header.Add("Accept", "application/json")
	req.Header.Add("Authorization", "Bearer "+cfg.DeepSeekToken)
	res, err := httpClient.Do(req)
	if err != nil {
		logger.Warn("failed to make request", "error", err)
		return nil
	}
	defer res.Body.Close()
	resp := models.DSBalance{}
	if err := json.NewDecoder(res.Body).Decode(&resp); err != nil {
		return nil
	}
	return &resp
}

func fetchORModels(free bool) ([]string, error) {
	resp, err := http.Get("https://openrouter.ai/api/v1/models")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		err := fmt.Errorf("failed to fetch or models; status: %s", resp.Status)
		return nil, err
	}
	data := &models.ORModels{}
	if err := json.NewDecoder(resp.Body).Decode(data); err != nil {
		return nil, err
	}
	orModelsData = data
	freeModels := data.ListModels(free)
	return freeModels, nil
}

// fetchOpenCodeGoModels fetches the model list from the OpenCode Go models
// endpoint, which uses the OpenAI /v1/models shape.
func fetchOpenCodeGoModels() ([]string, error) {
	if cfg.OpenCodeGoModelsAPI == "" {
		return nil, fmt.Errorf("opencode go models API is not configured")
	}
	req, err := http.NewRequest("GET", cfg.OpenCodeGoModelsAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gf-lt/1.0")
	if cfg.OpenCodeGoToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.OpenCodeGoToken)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("failed to fetch opencode go models; status: %s", resp.Status)
	}
	data := &models.LCPModels{}
	if err := json.NewDecoder(resp.Body).Decode(data); err != nil {
		return nil, err
	}
	return data.ListModels(), nil
}

// refreshOpenCodeGoModelsIfEmpty lazily fetches the OpenCode Go model list for
// callers (CLI /model, popups) that do not go through updateModelLists.
func refreshOpenCodeGoModelsIfEmpty() {
	if len(OpenCodeGoModels) > 0 {
		return
	}
	models, err := fetchOpenCodeGoModels()
	if err != nil {
		logger.Warn("failed to fetch opencode go models", "error", err)
		return
	}
	OpenCodeGoModels = models
}

func fetchLCPModels() ([]string, error) {
	resp, err := http.Get(cfg.FetchModelNameAPI)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		err := fmt.Errorf("failed to fetch or models; status: %s", resp.Status)
		return nil, err
	}
	data := &models.LCPModels{}
	if err := json.NewDecoder(resp.Body).Decode(data); err != nil {
		return nil, err
	}
	localModels := data.ListModels()
	return localModels, nil
}

// fetchLCPModelsWithLoadStatus returns models with "(loaded)" indicator for loaded models
func fetchLCPModelsWithLoadStatus() ([]string, error) {
	modelList, err := fetchLCPModelsWithStatus()
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(modelList.Data))
	li := 0 // loaded index
	for i, m := range modelList.Data {
		modelName := m.ID
		if m.Status.Value == "loaded" {
			modelName = models.LoadedMark + modelName
			li = i
		}
		result = append(result, modelName)
	}
	if li == 0 {
		return result, nil // no loaded modelList
	}
	loadedModel := result[li]
	result = append(result[:li], result[li+1:]...)
	return slices.Concat([]string{loadedModel}, result), nil
}

// fetchLCPModelsWithStatus returns the full LCPModels struct including status information.
func fetchLCPModelsWithStatus() (*models.LCPModels, error) {
	resp, err := http.Get(cfg.FetchModelNameAPI)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		err := fmt.Errorf("failed to fetch llama.cpp models; status: %s", resp.Status)
		return nil, err
	}
	data := &models.LCPModels{}
	if err := json.NewDecoder(resp.Body).Decode(data); err != nil {
		return nil, err
	}
	localModelsData = data
	return data, nil
}

// isModelLoaded checks if the given model ID is currently loaded in llama.cpp server.
func isModelLoaded(modelID string) (bool, error) {
	models, err := fetchLCPModelsWithStatus()
	if err != nil {
		return false, err
	}
	for _, m := range models.Data {
		if m.ID == modelID {
			return m.Status.Value == "loaded", nil
		}
	}
	return false, nil
}

func ModelHasVision(api, modelID string) bool {
	switch {
	case isOpenCodeGoAPI(api):
		// The models endpoint exposes no modality metadata, so fall back to the
		// model id (e.g. deepseek-v4-flash-vision-exp).
		return strings.Contains(strings.ToLower(modelID), "vision")
	case strings.Contains(api, "deepseek"):
		return false
	case strings.Contains(api, "openrouter"):
		resp, err := http.Get("https://openrouter.ai/api/v1/models")
		if err != nil {
			logger.Warn("failed to fetch OR models for vision check", "error", err)
			return false
		}
		defer resp.Body.Close()
		orm := &models.ORModels{}
		if err := json.NewDecoder(resp.Body).Decode(orm); err != nil {
			logger.Warn("failed to decode OR models for vision check", "error", err)
			return false
		}
		return orm.HasVision(modelID)
	default:
		models, err := fetchLCPModelsWithStatus()
		if err != nil {
			logger.Warn("failed to fetch LCP models for vision check", "error", err)
			return false
		}
		return models.HasVision(modelID)
	}
}

func UpdateToolCapabilities() {
	if !cfg.ToolUse {
		return
	}
	modelHasVision = false
	if cfg == nil || cfg.CurrentAPI == "" {
		logger.Warn("cannot determine model capabilities: cfg or CurrentAPI is nil")
		// tooler.RegisterWindowTools(modelHasVision)
		return
	}
	prevHasVision := modelHasVision
	modelHasVision = ModelHasVision(cfg.CurrentAPI, cfg.CurrentModel)
	if modelHasVision {
		logger.Info("model has vision support", "model", cfg.CurrentModel, "api", cfg.CurrentAPI)
	} else {
		logger.Info("model does not have vision support", "model", cfg.CurrentModel, "api", cfg.CurrentAPI)
		if windowToolsAvailable && !prevHasVision && !modelHasVision {
			showToast("window tools", "Window capture-and-view unavailable: model lacks vision support")
		}
	}
	// tooler.RegisterWindowTools(modelHasVision)
}

// monitorModelLoad starts a goroutine that periodically checks if the specified model is loaded.
func monitorModelLoad(modelID string) {
	go func() {
		timeout := time.After(2 * time.Minute) // max wait 2 minutes
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-timeout:
				logger.Debug("model load monitoring timeout", "model", modelID)
				return
			case <-ticker.C:
				loaded, err := isModelLoaded(modelID)
				if err != nil {
					logger.Debug("failed to check model status", "model", modelID, "error", err)
					continue
				}
				if loaded {
					showToast("model loaded", "Model "+modelID+" is now loaded and ready.")
					refreshChatDisplay()
					return
				}
			}
		}
	}()
}

// extractDetailedErrorFromBytes extracts detailed error information from response body bytes
func extractDetailedErrorFromBytes(body []byte, statusCode int) string {
	// Try to decompress gzip if the response is compressed
	if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err == nil {
			decompressed, err := io.ReadAll(reader)
			reader.Close()
			if err == nil {
				body = decompressed
			}
		}
	}
	// Try to parse as JSON to extract detailed error information
	var errorResponse map[string]any
	if err := json.Unmarshal(body, &errorResponse); err == nil {
		// Check if it's an error response with detailed information
		if errorData, ok := errorResponse["error"]; ok {
			if errorMap, ok := errorData.(map[string]any); ok {
				var errorMsg string
				if msg, ok := errorMap["message"]; ok {
					errorMsg = fmt.Sprintf("%v", msg)
				}
				var details []string
				if code, ok := errorMap["code"]; ok {
					details = append(details, fmt.Sprintf("Code: %v", code))
				}
				if metadata, ok := errorMap["metadata"]; ok {
					// Handle metadata which might contain raw error details
					if metadataMap, ok := metadata.(map[string]any); ok {
						if raw, ok := metadataMap["raw"]; ok {
							// Parse the raw error string if it's JSON
							var rawError map[string]any
							if rawStr, ok := raw.(string); ok && json.Unmarshal([]byte(rawStr), &rawError) == nil {
								if rawErrorData, ok := rawError["error"]; ok {
									if rawErrorMap, ok := rawErrorData.(map[string]any); ok {
										if rawMsg, ok := rawErrorMap["message"]; ok {
											return fmt.Sprintf("API Error: %s", rawMsg)
										}
									}
								}
							}
						}
					}
					details = append(details, fmt.Sprintf("Metadata: %v", metadata))
				}
				if len(details) > 0 {
					return fmt.Sprintf("API Error: %s (%s)", errorMsg, strings.Join(details, ", "))
				}
				return "API Error: " + errorMsg
			}
		}
	}
	// If not a structured error response, return the raw body with status
	return fmt.Sprintf("HTTP Status: %d, Response Body: %s", statusCode, string(body))
}

func finalizeRespStats(tokenCount int, startTime time.Time) {
	duration := time.Since(startTime).Seconds()
	var tps float64
	if duration > 0 {
		tps = float64(tokenCount) / duration
	}
	lastRespStats = &models.ResponseStats{
		Tokens:       tokenCount,
		Duration:     duration,
		TokensPerSec: tps,
	}
}

// sendMsgToLLM expects streaming resp
func sendMsgToLLM(body io.Reader) {
	choseChunkParser()
	// openrouter does not respect stop strings, so we have to cut the message ourselves
	stopStrings := chatBody.MakeStopSliceExcluding("", listChatRoles())

	// Read body content for potential dump on error
	bodyBytes, err := io.ReadAll(body)
	if err != nil {
		logger.Error("failed to read request body", "error", err)
		showToast("error", "apicall failed:"+err.Error())
		streamDone <- true
		return
	}

	// The request gets its own cancel handle so F6 can tear it down instead of
	// waiting for the next chunk. childCtx also carries the process shutdown
	// signal, so quitting does not leave a stream running.
	reqCtx, cancelReq := context.WithCancel(ctx)
	clearCancel := setInFlightCancel(cancelReq)
	defer func() {
		clearCancel()
		cancelReq()
	}()

	maxRetries := cfg.APIRetryMaxRetries()
	var (
		resp          *http.Response
		detailedError string
	)
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(reqCtx, "POST", cfg.CurrentAPI, bytes.NewReader(bodyBytes))
		if err != nil {
			logger.Error("newreq error", "error", err)
			showToast("error", "apicall failed:"+err.Error())
			streamDone <- true
			return
		}
		req.Header.Add("Accept", "application/json")
		req.Header.Add("Content-Type", "application/json")
		req.Header.Add("Authorization", "Bearer "+chunkParser.GetToken())
		// Do not set Accept-Encoding manually: net/http transparently
		// decompresses gzip only when it negotiated the encoding itself.
		if hp, ok := chunkParser.(headerProvider); ok {
			for name, value := range hp.GetHeaders() {
				req.Header.Set(name, value)
			}
		}
		// nolint
		resp, err = httpClient.Do(req)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				// F6 (or barge-in, or shutdown) cancelled us; the round is being
				// torn down on purpose, so say nothing about an "API error".
				logger.Info("request cancelled before the response started", "link", cfg.CurrentAPI)
				streamDone <- true
				return
			}
			if attempt < maxRetries {
				delay := apiRetryDelay(cfg, attempt+1, nil)
				logger.Warn("API request failed, retrying", "error", err, "attempt", attempt+1, "max_retries", maxRetries, "delay", delay, "link", cfg.CurrentAPI)
				showToast("API retry", fmt.Sprintf("Request failed, retrying in %s (%d/%d)", delay.Round(time.Second), attempt+1, maxRetries))
				if !sleepRetry(reqCtx, delay) {
					logger.Info("request cancelled while waiting to retry", "link", cfg.CurrentAPI)
					streamDone <- true
					return
				}
				continue
			}
			logger.Error("llamacpp api", "error", err)
			showToast("error", "apicall failed:"+err.Error())
			streamDone <- true
			return
		}
		if resp.StatusCode < 400 {
			break
		}
		// Check if the initial response is an error before starting to stream.
		// Read the response body to get detailed error information.
		respBodyBytes, readErr := io.ReadAll(resp.Body)
		respHeaders := resp.Header
		resp.Body.Close()
		if readErr != nil {
			logger.Error("failed to read error response body", "error", readErr, "status_code", resp.StatusCode)
			detailedError = fmt.Sprintf("HTTP Status: %d, Failed to read response body: %v", resp.StatusCode, readErr)
		} else {
			detailedError = extractDetailedErrorFromBytes(respBodyBytes, resp.StatusCode)
		}
		if attempt < maxRetries && shouldRetryAPIResponse(resp.StatusCode, detailedError) {
			delay := apiRetryDelay(cfg, attempt+1, respHeaders)
			logger.Warn("API returned retryable error status, retrying", "status_code", resp.StatusCode, "attempt", attempt+1, "max_retries", maxRetries, "delay", delay, "detailed_error", detailedError)
			showToast("API retry", fmt.Sprintf("HTTP %d, retrying in %s (%d/%d)", resp.StatusCode, delay.Round(time.Second), attempt+1, maxRetries))
			if !sleepRetry(reqCtx, delay) {
				logger.Info("request cancelled while waiting to retry", "link", cfg.CurrentAPI)
				streamDone <- true
				return
			}
			continue
		}
		break
	}
	if resp.StatusCode >= 400 {
		logger.Error("API returned error status", "status_code", resp.StatusCode, "detailed_error", detailedError)
		dumpRequestToFile(cfg.CurrentAPI, bodyBytes, chunkParser.GetToken(), resp.StatusCode)
		showToast("API Error", detailedError)
		streamDone <- true
		return
	}
	//
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	counter := uint32(0)
	tokenCount := 0
	startTime := time.Now()
	// thinkingBlockOpen tracks whether a <think> block is currently open, so
	// interleaved reasoning/content produces correctly delimited blocks.
	thinkingBlockOpen := false
	// Accumulate streaming tool calls by index for multi-tool-call support
	type streamingToolCall struct {
		Index int
		ID    string
		Name  string
		Args  string
	}
	toolCallAcc := make(map[int]*streamingToolCall)
	defer func() {
		// Compile completed tool calls when streaming finishes
		if len(toolCallAcc) > 0 {
			indices := make([]int, 0, len(toolCallAcc))
			for idx := range toolCallAcc {
				indices = append(indices, idx)
			}
			sort.Ints(indices)
			calls := make([]models.ToolCall, 0, len(indices))
			for _, idx := range indices {
				tc := toolCallAcc[idx]
				calls = append(calls, models.ToolCall{
					ID:   tc.ID,
					Type: "function",
					FuncCall: models.ToolCallFunction{
						Name: tc.Name,
						Args: tc.Args,
					},
				})
			}
			lastCompletedToolCalls = calls
		}
	}()
	defer func() {
		finalizeRespStats(tokenCount, startTime)
	}()
	for {
		var (
			answerText string
			chunk      *models.TextChunk
		)
		counter++
		// to stop from spiriling in infinity read of bad bytes that happens with poor connection
		if cfg.ChunkLimit > 0 && counter > cfg.ChunkLimit {
			logger.Warn("response hit chunk limit", "limit", cfg.ChunkLimit)
			streamDone <- true
			break
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			// A cancelled request surfaces here as "context canceled" (or a
			// truncated read). That is F6 doing its job, not a broken stream.
			if errors.Is(err, context.Canceled) || interruptResp.Load() {
				logger.Info("request cancelled mid-stream", "link", cfg.CurrentAPI)
				streamDone <- true
				break
			}
			// Check if this is an EOF error and if the response contains detailed error information
			if err == io.EOF {
				// For streaming responses, we may have already consumed the error body
				// So we'll use the original status code to provide context
				detailedError := fmt.Sprintf("Streaming connection closed unexpectedly (Status: %d). This may indicate an API error. Check your API provider and model settings.", resp.StatusCode)
				logger.Error("error reading response body", "error", err, "detailed_error", detailedError,
					"status_code", resp.StatusCode, "user_role", cfg.UserRole, "parser", chunkParser, "link", cfg.CurrentAPI)
				showToast("API Error", detailedError)
			} else {
				logger.Error("error reading response body", "error", err, "line", string(line),
					"user_role", cfg.UserRole, "parser", chunkParser, "link", cfg.CurrentAPI)
				// if err.Error() != "EOF" {
				showToast("API error", err.Error())
			}
			streamDone <- true
			break
			// }
			// continue
		}
		// SSE may carry comment/keepalive lines (": keep-alive") or blank
		// separators, which are not events. Skip them instead of feeding
		// fragments such as "-alive\n" into the JSON parser.
		line = bytes.TrimSuffix(line, []byte("\n"))
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 || line[0] == ':' {
			if interruptResp.Load() {
				goto interrupt // get unstuck from bad connection
			}
			continue
		}
		// starts with -> data:
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		line = bytes.TrimSpace(line[5:])
		logger.Debug("debugging resp", "line", string(line))
		if bytes.Equal(line, []byte("[DONE]")) {
			streamDone <- true
			break
		}
		if bytes.Equal(line, []byte("ROUTER PROCESSING")) {
			continue
		}
		chunk, err = chunkParser.ParseChunk(line)
		if err != nil {
			logger.Error("error parsing response body", "error", err,
				"line", string(line), "url", cfg.CurrentAPI)
			showToast("LLM Response Error", "Failed to parse LLM response: "+err.Error())
			streamDone <- true
			break
		}
		// // problem: this catches any mention of the word 'error'
		// Handle error messages in response content
		// example needed, since llm could use the word error in the normal msg
		// if string(line) != "" && strings.Contains(strings.ToLower(string(line)), "error") {
		// 	logger.Error("API error response detected", "line", line, "url", cfg.CurrentAPI)
		// 	streamDone <- true
		// 	break
		// }
		if counter == 0 {
			chunk.Chunk = strings.TrimPrefix(chunk.Chunk, " ")
		}
		// Handle reasoning chunks - stream them immediately as they arrive.
		// Track open/close per block rather than once per response: some models
		// interleave reasoning with content, and a single hasReasoning/reasoningSent
		// pair silently dropped every thinking block after the first.
		if chunk.Reasoning != "" {
			if !thinkingBlockOpen {
				chunkChan <- "<think>"
				tokenCount++
				thinkingBlockOpen = true
			}
			// Stream reasoning content immediately
			answerText = strings.ReplaceAll(chunk.Reasoning, "\n\n", "\n")
			if answerText != "" {
				chunkChan <- answerText
				tokenCount++
			}
		}
		// Close the thinking block before streaming actual content
		if chunk.Chunk != "" && thinkingBlockOpen {
			chunkChan <- "</think>"
			tokenCount++
			thinkingBlockOpen = false
		}
		// bot sends way too many \n
		answerText = strings.ReplaceAll(chunk.Chunk, "\n\n", "\n")
		// Accumulate text to check for stop strings that might span across chunks
		// check if chunk is in stopstrings => stop
		// this check is needed only for openrouter /v1/completion, since it does not respect stop slice
		if chunkParser.GetAPIType() == models.APITypeCompletion &&
			slices.Contains(stopStrings, answerText) {
			logger.Debug("stop string detected on client side for completion endpoint", "stop_string", answerText)
			streamDone <- true
			break
		}
		if answerText != "" {
			chunkChan <- answerText
			tokenCount++
		}
		// Accumulate tool call deltas by index for multi-tool-call support.
		// Some providers send the last argument deltas in the same chunk that
		// carries finish_reason, so this must run before the finish check.
		for _, tc := range chunk.ToolCalls {
			acc, ok := toolCallAcc[tc.Index]
			if !ok {
				acc = &streamingToolCall{Index: tc.Index}
				toolCallAcc[tc.Index] = acc
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Function.Name != "" {
				acc.Name = tc.Function.Name
			}
			acc.Args += tc.Function.Arguments
		}
		if chunk.Finished {
			// Close the thinking block if it is still open
			if thinkingBlockOpen {
				chunkChan <- "</think>"
				tokenCount++
			}
			streamDone <- true
			break
		}
	interrupt:
		if interruptResp.Load() { // read bytes, so it would not get into beginning of the next req
			logger.Info("interrupted bot response", "chunk_counter", counter)
			streamDone <- true
			break
		}
	}
}

func roleToIcon(role string) string {
	return "<" + role + ">: "
}

// enqueueChatRound hands a round to chatWatcher without blocking the caller.
//
// chatRoundChan holds one queued request and its senders are the tview event
// goroutine (Esc-to-send, private-message resume) and chatRound itself, which
// re-enqueues a continuation after every tool call. A plain send from chatRound
// therefore deadlocks the whole program whenever the user queued a message
// while a round was running: the watcher parks inside chatRound waiting for
// buffer space that only the watcher itself can free. Dropping the duplicate
// is the safe trade - the queued round runs next and the tool results are
// already in chatBody.Messages, so the model still sees them.
func enqueueChatRound(req *models.ChatRoundReq) bool {
	return enqueueRound(chatRoundChan, req)
}

// enqueueRound is enqueueChatRound with the channel passed in, so the
// non-blocking contract can be tested without the process-wide watcher draining
// the queue from under the test.
func enqueueRound(ch chan *models.ChatRoundReq, req *models.ChatRoundReq) bool {
	if req == nil || ch == nil {
		return false
	}
	select {
	case ch <- req:
		return true
	default:
		if logger != nil {
			logger.Warn("chatRoundChan is full, dropping round request", "role", req.Role)
		}
		return false
	}
}

func chatWatcher(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case chatRoundReq := <-chatRoundChan:
			if err := chatRound(chatRoundReq); err != nil {
				logger.Error("failed to chatRound", "err", err)
			}
		}
	}
}

// spinnerTitle picks the input box title for the current activity. tool state
// takes priority because a tool can keep running after the LLM round that
// requested it has already cleared botRespMode.
func spinnerTitle(spin, botPersona string, botBusy, toolBusy bool) string {
	switch {
	case toolBusy:
		return spin + " tool"
	case botBusy:
		return spin + " " + botPersona + " (F6 to interrupt)"
	default:
		return "input"
	}
}

// startSpinner runs one persistent ticker for the lifetime of the TUI. A
// per-round spinner goroutine could exit in the gap between botRespMode being
// cleared at the end of an LLM round and toolRunningMode being set when the
// tool call starts, leaving a long-running tool with the "input" title.
func startSpinner() {
	spinners := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	var i int
	active := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		toolBusy := toolRunningMode.Load()
		botBusy := botRespMode.Load()
		if !toolBusy && !botBusy {
			if active {
				active = false
				app.QueueUpdateDraw(func() {
					textArea.SetTitle("input")
				})
			}
			continue
		}
		active = true
		spin := spinners[i%len(spinners)]
		i++
		botPersona := cfg.AssistantRole
		if cfg.WriteNextMsgAsCompletionAgent != "" {
			botPersona = cfg.WriteNextMsgAsCompletionAgent
		}
		title := spinnerTitle(spin, botPersona, botBusy, toolBusy)
		app.QueueUpdateDraw(func() {
			textArea.SetTitle(title)
		})
	}
}

// resumeTargetIndex returns the message a Resume round should continue. Tool
// responses and system messages are not conversational targets: appending
// model output to a tool result corrupts the transcript.
func resumeTargetIndex(msgs []models.RoleMsg) (int, bool) {
	idx := lastNonStampIndex(msgs)
	if idx < 0 {
		return -1, false
	}
	role := msgs[idx].Role
	if role == "system" || role == "tool" || (cfg != nil && role == cfg.ToolRole) {
		return idx, false
	}
	return idx, true
}

func chatRound(r *models.ChatRoundReq) error {
	// A nudge waits in chatRoundChan behind whatever else is queued; if the user
	// started talking in the meantime, drop it instead of injecting a proactive
	// message into an active conversation. The ticker applies the same
	// quiet-period gate — this one covers the race between the two.
	if r.Proactive && !proactiveIdleReached() {
		logger.Info("proactive nudge dropped: conversation is active")
		return nil
	}
	interruptResp.Store(false)
	botRespMode.Store(true)
	if r.Inject != nil {
		// Requested from another goroutine (e.g. the proactive nudge); safe
		// here because chatRound is the only place messages are appended.
		// If the previous nudge never produced a message, replace its dangling
		// thought instead of stacking a second one on top of it.
		dropStaleNudge()
		// The stopwatch runs in message history: a separate tool-role message
		// holding only the stamp records when her previous turn happened, and
		// separates the nudge from that message instead of gluing them together
		// with her earlier reply. When the general TimestampMode feature is on,
		// it supplies the marker instead, so the nudge does not get two.
		if r.TimeMarker != "" && timestampMode() == TimestampOff {
			chatBody.Messages = append(chatBody.Messages, models.RoleMsg{
				Role: cfg.ToolRole, Content: r.TimeMarker,
			})
		}
		appendChatMessage(*r.Inject, false)
		logger.Debug("injected msg into chatBody", "role", r.Inject.Role, "len", len(r.Inject.Content))
	}
	updateStatusLine()
	botPersona := cfg.AssistantRole
	if cfg.WriteNextMsgAsCompletionAgent != "" {
		botPersona = cfg.WriteNextMsgAsCompletionAgent
	}
	defer func() {
		botRespMode.Store(false)
		ClearImageAttachments()
		lastRoundEnd.Store(time.Now().UnixNano())
	}()
	// check that there is a model set to use if is not local
	choseChunkParser()
	toolLoopGuard.Reset()
	maybeAutoCompact()
	reader, err := chunkParser.FormMsg(r.UserMsg, r.Role, r.Resume)
	if reader == nil || err != nil {
		logger.Error("empty reader from msgs", "role", r.Role, "error", err)
		return err
	}
	if cfg.SkipLLMResp {
		// The nudge is already in history but no reply will follow (F10 is on),
		// so remember it as unanswered: the next nudge replaces it instead of
		// stacking a second orphan thought on top of it.
		if r.Inject != nil {
			setStaleNudge(r.Inject.Content)
		}
		return nil
	}
	go sendMsgToLLM(reader)
	logger.Debug("looking at vars in chatRound", "msg", r.UserMsg, "regen", r.Regen, "resume", r.Resume)
	liveTUI := !cfg.CLIMode && liveView != nil
	msgIdx := len(chatBody.Messages)
	if !r.Resume {
		// Add the "before" marker first, then point msgIdx at the assistant
		// message itself so streaming updates the right entry. In "after" mode
		// the marker is appended once the turn is known to be complete.
		if timestampMode() == TimestampBefore && isConversationalRole(botPersona) {
			chatBody.Messages = append(chatBody.Messages, newTimestampMessage(time.Now()))
		}
		msgIdx = len(chatBody.Messages)
		// Add empty message to chatBody immediately so it persists during Alt+T toggle
		chatBody.Messages = append(chatBody.Messages, models.RoleMsg{
			Role: botPersona, Content: "",
		})
		nl := "\n\n"
		prevText := cliPrevOutput
		if cfg.CLIMode {
			if strings.HasSuffix(prevText, nl) {
				nl = ""
			} else if strings.HasSuffix(prevText, "\n") {
				nl = "\n"
			}
		} else {
			prevText = textView.GetText(true)
			if strings.HasSuffix(prevText, nl) {
				nl = ""
			} else if strings.HasSuffix(prevText, "\n") {
				nl = "\n"
			}
		}
		outputHandler.Writef("%s[-:-:b](%d) %s[-:-:-]\n", nl, msgIdx, roleToIcon(botPersona))
	} else {
		// Continue the last real message, skipping a trailing "after" marker.
		var ok bool
		msgIdx, ok = resumeTargetIndex(chatBody.Messages)
		if !ok {
			if msgIdx < 0 {
				logger.Error("resume round has no message to continue")
			} else {
				logger.Warn("refusing to resume a non-conversational message",
					"role", chatBody.Messages[msgIdx].Role)
			}
			return nil
		}
	}
	respText := strings.Builder{}
	// Variables for handling thinking blocks during streaming
	inThinkingBlock := false
	thinkingBuffer := strings.Builder{}
	justExitedThinkingCollapsed := false
	handleLiveChunk := func(chunk string, allowTTS bool) {
		appendResp := func(s string) {
			if s == "" {
				return
			}
			respText.WriteString(s)
			if !r.Resume {
				chatBody.Messages[msgIdx].Content = respText.String()
			}
		}
		emit := func(part string, thinking bool) {
			if part == "" {
				return
			}
			appendResp(part)
			if thinking {
				thinkingBuffer.WriteString(part)
				if thinkingCollapsed {
					setLivePanel(livePanelThinking, thinkingBuffer.String())
				} else {
					outputHandler.Write(part)
					if cfg.AutoScrollEnabled {
						outputHandler.ScrollToEnd()
					}
				}
				return
			}
			// The visible reply always streams into the transcript. In
			// collapsed thinking mode only the thinking tail belongs in the
			// live panel; routing the reply there too put the answer in the
			// wrong widget and made it jump into the transcript only when
			// the round finished.
			outputHandler.Write(part)
			if cfg.AutoScrollEnabled {
				outputHandler.ScrollToEnd()
			}
			if allowTTS && cfg.TTS_ENABLED {
				ttsTextQueued(part)
			}
		}
		for len(chunk) > 0 {
			if inThinkingBlock {
				closeTag := "</think>"
				if idx := strings.Index(chunk, closeTag); idx >= 0 {
					part := chunk[:idx+len(closeTag)]
					emit(part, true)
					chunk = chunk[idx+len(closeTag):]
					inThinkingBlock = false
					continue
				}
				emit(chunk, true)
				return
			}
			if strings.HasPrefix(chunk, "<think>") {
				inThinkingBlock = true
				thinkingBuffer.Reset()
				continue
			}
			emit(chunk, false)
			return
		}
	}
out:
	for {
		select {
		case chunk := <-chunkChan:
			if liveTUI {
				handleLiveChunk(chunk, true)
				continue
			}
			// Handle thinking blocks during streaming
			if strings.HasPrefix(chunk, "<think>") && !inThinkingBlock {
				// Start of thinking block
				inThinkingBlock = true
				thinkingBuffer.Reset()
				thinkingBuffer.WriteString(chunk)
				if thinkingCollapsed {
					// Show placeholder immediately when thinking starts in collapsed mode
					outputHandler.Write("[yellow::i][thinking... (press Alt+T to expand)][-:-:-]")
					if cfg.AutoScrollEnabled {
						outputHandler.ScrollToEnd()
					}
					respText.WriteString(chunk)
					continue
				}
			} else if inThinkingBlock {
				thinkingBuffer.WriteString(chunk)
				if strings.Contains(chunk, "</think>") {
					// End of thinking block
					inThinkingBlock = false
					if thinkingCollapsed {
						// Thinking already displayed as placeholder, just update respText
						respText.WriteString(chunk)
						justExitedThinkingCollapsed = true
						if cfg.AutoScrollEnabled {
							outputHandler.ScrollToEnd()
						}
						continue
					}
					// If not collapsed, fall through to normal display
				} else if thinkingCollapsed {
					// Still in thinking block and collapsed - just buffer, don't display
					respText.WriteString(chunk)
					continue
				}
				// If not collapsed, fall through to normal display
			}
			// Add spacing after collapsed thinking block before real response
			if justExitedThinkingCollapsed {
				chunk = "\n\n" + chunk
				justExitedThinkingCollapsed = false
			}
			outputHandler.Write(chunk)
			respText.WriteString(chunk)
			// Update the message in chatBody.Messages so it persists during Alt+T
			if !r.Resume {
				chatBody.Messages[msgIdx].Content = respText.String()
			}
			if cfg.AutoScrollEnabled {
				outputHandler.ScrollToEnd()
			}
			// Send chunk to audio stream handler
			if cfg.TTS_ENABLED {
				ttsTextQueued(chunk)
			}
		case <-streamDone:
			// If the round was interrupted (F6 or live barge-in), drain the
			// buffered chunks for display but do not hand them to TTS: the
			// orator's chunk handler clears its interrupt flag, so feeding them
			// would make it speak the very text the user just cut off.
			interrupted := interruptResp.Load()
			for len(chunkChan) > 0 {
				chunk := <-chunkChan
				if liveTUI {
					handleLiveChunk(chunk, !interrupted)
					continue
				}
				outputHandler.Write(chunk)
				respText.WriteString(chunk)
				if cfg.AutoScrollEnabled {
					outputHandler.ScrollToEnd()
				}
				if cfg.TTS_ENABLED && !interrupted {
					ttsTextQueued(chunk)
				}
			}
			if cfg.TTS_ENABLED && !interrupted {
				signalTTSFlush()
			}
			break out
		}
	}
	if liveTUI {
		clearLivePanel()
	}
	var msgStats *models.ResponseStats
	if lastRespStats != nil {
		msgStats = &models.ResponseStats{
			Tokens:       lastRespStats.Tokens,
			Duration:     lastRespStats.Duration,
			TokensPerSec: lastRespStats.TokensPerSec,
		}
		lastRespStats = nil
	}
	if msgIdx >= len(chatBody.Messages) {
		botRespMode.Store(false)
		cleanChatBody()
		refreshChatDisplay()
		updateStatusLine()
		if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
			logger.Warn("failed to update storage", "error", err, "name", activeChatName)
		}
		if cfg.CLIMode && cliRespDone != nil {
			select {
			case cliRespDone <- true:
			default:
			}
		}
		return nil
	}
	if r.Resume {
		// The reply belongs to the last message (proactive nudge / Alt+T
		// continue prefill it). Applying the StoreThinking policy here too:
		// the injected part may be a think block and a resume round must
		// not keep it when the user opted out.
		last := &chatBody.Messages[msgIdx]
		last.Content += stripOverlappingPrefix(last.Content, respText.String())
		last.Content = applyThinkingStorage(last.Content)
		*last = *processMessageTag(last)
		if msgStats != nil && last.Role != cfg.ToolRole {
			last.Stats = msgStats
		}
	} else {
		msg := &chatBody.Messages[msgIdx]
		msg.Content = applyThinkingStorage(respText.String())
		*msg = *processMessageTag(msg)
		if msgStats != nil && msg.Role != cfg.ToolRole {
			msg.Stats = msgStats
		}
		stopTTSIfNotForUser(msg)
	}
	// Remember an unanswered nudge so the next round can replace it; a round
	// that produced visible text clears the state.
	trackNudgeOutcome(r.Inject, respText.String())
	botRespMode.Store(false)
	cleanChatBody()
	refreshChatDisplay()
	updateStatusLine()
	fetchSlotTokens()
	// bot msg is done; now check it for func call
	// logChat(activeChatName, chatBody.Messages)
	if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
		logger.Warn("failed to update storage", "error", err, "name", activeChatName)
	}
	// Strip think blocks before parsing for tool calls
	respTextNoThink := models.ThinkRE.ReplaceAllString(respText.String(), "")
	if interruptResp.Load() {
		return nil
	}
	// Check for accumulated streaming tool calls (chat API multi-tool-call support)
	if len(lastCompletedToolCalls) > 0 {
		calls := lastCompletedToolCalls
		lastCompletedToolCalls = nil
		if handleBatchToolCalls(respTextNoThink, calls) {
			return nil
		}
	}
	// roll block
	rollReq := models.RollRE.FindString(respTextNoThink)
	if rollReq != "" && !cfg.DisableRoll {
		rollRespText := rollReqToRollResult(rollReq)
		// make tool msg
		chatBody.Messages = append(chatBody.Messages, models.RoleMsg{
			Role: cfg.ToolRole, Content: rollRespText,
		})
		outputHandler.Writef("%s[-:-:b](%d) %s[-:-:-]\n%s\n", "\n",
			len(chatBody.Messages), roleToIcon(cfg.ToolRole), rollRespText)
	}
	// Fall back to legacy tool call detection (regex on text / completion endpoint)
	if findCall(respTextNoThink, "") {
		// Tool was found and executed, subsequent chatRound will signal cliRespDone when complete
		return nil
	}
	// The assistant turn is complete (no tool call will follow), so this is
	// where the "after" marker belongs. Persist it before signaling completion.
	if timestampMode() == TimestampAfter {
		appendAssistantTimestamp()
		if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
			logger.Warn("failed to update storage", "error", err, "name", activeChatName)
		}
		refreshChatDisplay()
		updateStatusLine()
	}
	// Check if this message was sent privately to specific characters. If so,
	// AutoTurn will start another LLM round, so this response is still in-between
	// and must not fire the final-response notification.
	// Skip the trailing timestamp marker when looking for the message that
	// may have been addressed to another character.
	continued := false
	if cfg.AutoTurn {
		lastIdx := lastNonStampIndex(chatBody.Messages)
		if lastIdx >= 0 {
			lastMsg := chatBody.Messages[lastIdx]
			if len(lastMsg.KnownTo) > 0 {
				if recipient, ok := getValidKnowToRecipient(&lastMsg); ok && recipient != "" {
					continued = true
				}
			}
		}
	}
	if !continued && !interruptResp.Load() && !cfg.MissionMode {
		notifyFinalResponse(respTextNoThink)
	}
	// No tool call and no continuation - signal completion now
	if cfg.CLIMode && cliRespDone != nil {
		select {
		case cliRespDone <- true:
		default:
		}
	}
	// Check if this message was sent privately to specific characters
	// If so, trigger those characters to respond if that char is not controlled by user
	// perhaps we should have narrator role to determine which char is next to act
	if cfg.AutoTurn {
		lastIdx := lastNonStampIndex(chatBody.Messages)
		if lastIdx >= 0 {
			lastMsg := chatBody.Messages[lastIdx]
			if len(lastMsg.KnownTo) > 0 {
				triggerPrivateMessageResponses(&lastMsg)
			}
		}
	}
	return nil
}

func cleanChatBody() {
	if chatBody == nil || chatBody.Messages == nil {
		return
	}
	// Tool request cleaning is now configurable via AutoCleanToolCallsFromCtx (default false)
	// /completion msg where part meant for user and other part tool call
	// chatBody.Messages = cleanToolCalls(chatBody.Messages)
	chatBody.Messages = consolidateAssistantMessages(chatBody.Messages)
}

// applyThinkingStorage applies the StoreThinking policy to a finished message.
// StoreThinking is about persistence/display only; whether thinking goes to the
// LLM is StripThinkingFromAPI's business (helpfuncs.go: stripThinkingFromMsg).
func applyThinkingStorage(content string) string {
	if cfg.ShouldStoreThinking() {
		return content
	}
	return strings.TrimSpace(models.ThinkRE.ReplaceAllString(content, ""))
}

// convertJSONToMapStringString unmarshals JSON into map[string]interface{} and converts all values to strings.
func convertJSONToMapStringString(jsonStr string) (map[string]string, error) {
	// Extract JSON object from string - models may output extra text after JSON
	jsonStr = extractJSON(jsonStr)
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(jsonStr), &raw); err != nil {
		return nil, err
	}
	result := make(map[string]string, len(raw))
	for k, v := range raw {
		switch val := v.(type) {
		case string:
			result[k] = val
		case float64:
			result[k] = strconv.FormatFloat(val, 'f', -1, 64)
		case int, int64, int32:
			// json.Unmarshal converts numbers to float64, but handle other integer types if they appear
			result[k] = fmt.Sprintf("%v", val)
		case bool:
			result[k] = strconv.FormatBool(val)
		case nil:
			result[k] = ""
		default:
			// arrays/objects: preserve the JSON shape (a %v dump is not parseable
			// downstream, which breaks MCP servers with array/object args)
			b, err := json.Marshal(val)
			if err != nil {
				result[k] = fmt.Sprintf("%v", val)
			} else {
				result[k] = string(b)
			}
		}
	}
	return result, nil
}

// extractJSON finds the first { and last } to extract only the JSON object
// This handles cases where models output extra text after JSON
func extractJSON(s string) string {
	// Try direct parse first - if it works, return as-is
	var dummy map[string]interface{}
	if err := json.Unmarshal([]byte(s), &dummy); err == nil {
		return s
	}
	// Otherwise find JSON boundaries
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

// unmarshalFuncCall unmarshals a JSON tool call, converting numeric arguments to strings.
func unmarshalFuncCall(jsonStr string) (*models.FuncCall, error) {
	type tempFuncCall struct {
		ID   string                 `json:"id,omitempty"`
		Name string                 `json:"name"`
		Args map[string]interface{} `json:"args"`
	}
	var temp tempFuncCall
	if err := json.Unmarshal([]byte(jsonStr), &temp); err != nil {
		return nil, err
	}
	fc := &models.FuncCall{
		ID:   temp.ID,
		Name: temp.Name,
		Args: make(map[string]string, len(temp.Args)),
	}
	for k, v := range temp.Args {
		switch val := v.(type) {
		case string:
			fc.Args[k] = val
		case float64:
			fc.Args[k] = strconv.FormatFloat(val, 'f', -1, 64)
		case int, int64, int32:
			fc.Args[k] = fmt.Sprintf("%v", val)
		case bool:
			fc.Args[k] = strconv.FormatBool(val)
		case nil:
			fc.Args[k] = ""
		default:
			// arrays/objects: preserve the JSON shape (a %v dump is not parseable
			// downstream, which breaks MCP servers with array/object args)
			b, err := json.Marshal(val)
			if err != nil {
				fc.Args[k] = fmt.Sprintf("%v", val)
			} else {
				fc.Args[k] = string(b)
			}
		}
	}
	return fc, nil
}

// handleBatchToolCalls processes multiple tool calls from a single assistant response.
// It executes each tool, collects all results, and adds them to the chat history.
func handleBatchToolCalls(textContent string, toolCalls []models.ToolCall) bool {
	if len(toolCalls) == 0 {
		return false
	}
	// Update the last assistant message with all tool calls
	lastMsgIdx := len(chatBody.Messages) - 1
	if lastMsgIdx < 0 {
		return false
	}
	chatBody.Messages[lastMsgIdx].Content = textContent
	chatBody.Messages[lastMsgIdx].ToolCalls = toolCalls
	for i := range toolCalls {
		toolCalls[i] = ensureToolCallShape(toolCalls[i])
	}
	chatBody.Messages[lastMsgIdx].ToolCalls = toolCalls
	if toolLoopGuard.shouldStop(toolCalls) {
		batchKey := toolBatchKey(toolCalls)
		count := toolLoopGuard.count
		logger.Warn("tool loop guard stopped repeated batch", "batch", batchKey, "count", count)
		toolLoopGuard.Reset()
		chatBody.Messages[lastMsgIdx].Content = textContent + fmt.Sprintf("\n\n[stopped: repeated tool batch x%d — no more tool calls were run]", count)
		cleanChatBody()
		refreshChatDisplay()
		updateStatusLine()
		if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
			logger.Warn("failed to update storage", "error", err, "name", activeChatName)
		}
		return false
	}
	// Check if any tool call requires VRAM management (unload LLM, let MCP use VRAM, reload)
	var origModel string
	if mcpManager != nil {
		for _, tc := range toolCalls {
			logger.Debug("handleBatchToolCalls: checking VRAM-free tool", "name", tc.FuncCall.Name, "mcpManager", mcpManager != nil)
			if mcpManager.IsVRAMFreeTool(tc.FuncCall.Name) {
				logger.Info("handleBatchToolCalls: freeing VRAM for MCP tool", "name", tc.FuncCall.Name)
				origModel = unloadModelForVRAM()
				break
			}
		}
	}
	if origModel == "" {
		logger.Debug("handleBatchToolCalls: no VRAM-free tool found, skipping unload")
	}
	for _, tc := range toolCalls {
		executeOneToolCall(tc)
	}
	// Reload the original model if it was unloaded for VRAM management
	if origModel != "" {
		reloadModel(origModel)
	}
	cleanChatBody()
	refreshChatDisplay()
	updateStatusLine()
	if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
		logger.Warn("failed to update storage", "error", err, "name", activeChatName)
	}
	// Trigger the assistant to continue with the collected results
	crr := &models.ChatRoundReq{
		Role: cfg.AssistantRole,
	}
	enqueueChatRound(crr)
	return true
}

// extractImagesFromToolResponse scans a tool response string for [image: /path] markers
// and returns existing image file paths.
func extractImagesFromToolResponse(toolMsg string) []string {
	matches := imagePathRe.FindAllStringSubmatch(toolMsg, -1)
	var paths []string
	for _, m := range matches {
		if len(m) >= 2 {
			p := strings.TrimSpace(m[1])
			if _, err := os.Stat(p); err == nil && tools.IsImageFile(p) {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

// extractOriginalImagePath scans a tool response string for the original image
// path from the server's TextContent (e.g. "Image saved to: /path/file.png").
// Returns empty string if not found.
func extractOriginalImagePath(toolMsg string) string {
	matches := originalImagePathRe.FindStringSubmatch(toolMsg)
	if len(matches) >= 2 {
		return strings.TrimSpace(matches[1])
	}
	return ""
}

// executeOneToolCall executes a single tool call, appends its response to chatBody.Messages.
func executeOneToolCall(tc models.ToolCall) {
	args, err := convertJSONToMapStringString(tc.FuncCall.Args)
	if err != nil {
		logger.Error("failed to parse tool call args", "name", tc.FuncCall.Name, "args", tc.FuncCall.Args, "error", err)
		// Every assistant tool_call needs a matching tool response or the
		// next API request has an unpaired call and the model cannot recover.
		toolMsg := fmt.Sprintf("[tool_error: invalid_args] failed to parse %s arguments: %s\nhint: arguments must be a complete JSON object matching the tool schema; retry with valid JSON", tc.FuncCall.Name, err)
		outputHandler.Writef("\n%s\n%s", formatToolCallLine(tc.FuncCall.Name, tc.FuncCall.Args, "red"), formatToolOutputBlock(toolMsg))
		appendToolResponseMsg(tc, models.RoleMsg{
			Role:    cfg.ToolRole,
			Content: toolMsg,
		})
		return
	}
	// Command policy (veto/confirm) is enforced inside the bash tool itself,
	// so there is no check to repeat here - see tools/dangerous.go.
	outputHandler.Writef("\n%s", formatToolCallLine(tc.FuncCall.Name, tc.FuncCall.Args, "yellow"))
	toolRunningMode.Store(true)
	resp, toolErr := tools.CallToolWithAgent(tc.FuncCall.Name, args)
	toolRunningMode.Store(false)
	toolMsg := string(resp)
	logger.Info("llm used a tool call", "tool_name", tc.FuncCall.Name, "args", args, "id", tc.ID, "cwd", tools.GetFSRoot(), "resp", toolMsg)
	var toolResponseMsg models.RoleMsg
	if strings.HasPrefix(strings.TrimSpace(toolMsg), `{"type":"multimodal_content"`) {
		multimodalResp := models.MultimodalToolResp{}
		if err := json.Unmarshal([]byte(toolMsg), &multimodalResp); err == nil && multimodalResp.Type == "multimodal_content" {
			var contentParts []any
			var textParts []string
			for _, part := range multimodalResp.Parts {
				switch part["type"] {
				case "text":
					textParts = append(textParts, part["text"])
					contentParts = append(contentParts, models.TextContentPart{Type: "text", Text: part["text"]})
				case "image_url":
					contentParts = append(contentParts, models.ImageContentPart{
						Type: "image_url",
						Path: part["path"],
						ImageURL: struct {
							URL string `json:"url"`
						}{URL: part["url"]},
					})
				}
			}
			toolResponseMsg = models.RoleMsg{
				Role:            cfg.ToolRole,
				ContentParts:    contentParts,
				HasContentParts: true,
				ToolCallID:      tc.ID,
				Content:         strings.Join(textParts, "\n"),
			}
		} else {
			toolResponseMsg = models.RoleMsg{
				Role:       cfg.ToolRole,
				Content:    toolMsg,
				ToolCallID: tc.ID,
			}
		}
	} else {
		imagePaths := extractImagesFromToolResponse(toolMsg)
		originalPath := extractOriginalImagePath(toolMsg)
		if len(imagePaths) > 0 || originalPath != "" {
			if len(imagePaths) == 0 {
				imagePaths = append(imagePaths, originalPath)
			}
			var contentParts []any
			contentParts = append(contentParts, models.TextContentPart{Type: "text", Text: toolMsg})
			for _, p := range imagePaths {
				displayPath := originalPath
				if displayPath == "" {
					displayPath = p
				}
				imageURL, err := models.CreateImageURLFromPath(displayPath)
				if err != nil {
					logger.Error("failed to create image URL from tool response",
						"error", err, "path", displayPath)
					continue
				}
				contentParts = append(contentParts, models.ImageContentPart{
					Type: "image_url",
					Path: displayPath,
					ImageURL: struct {
						URL string `json:"url"`
					}{URL: imageURL},
				})

			}
			if len(contentParts) > 0 {
				toolResponseMsg = models.RoleMsg{
					Role:            cfg.ToolRole,
					Content:         toolMsg,
					ContentParts:    contentParts,
					HasContentParts: true,
					ToolCallID:      tc.ID,
				}
			} else {
				toolResponseMsg = models.RoleMsg{
					Role:       cfg.ToolRole,
					Content:    toolMsg,
					ToolCallID: tc.ID,
				}
			}
		} else {
			toolResponseMsg = models.RoleMsg{
				Role:       cfg.ToolRole,
				Content:    toolMsg,
				ToolCallID: tc.ID,
			}
		}
	}
	// The returned error, not the rendered text, is the authoritative signal.
	// IsFailure excludes denials: refusing a destructive command is a correct
	// outcome, and charging a mission failure for it only teaches the solver to
	// look for a workaround.
	if tools.IsMissionMode() {
		switch {
		case toolErr == nil:
			tools.GetCurrentMission().ResetFailures()
		case models.IsFailure(toolErr):
			tools.GetCurrentMission().AddFailure()
			logger.Info("mission tool failure", "tool", tc.FuncCall.Name,
				"code", models.ErrorCodeOf(toolErr), "error", toolErr)
		default:
			// denied: not a failure, but also not a success worth rewarding
			logger.Info("mission tool denied", "tool", tc.FuncCall.Name, "error", toolErr)
		}
	}
	if tools.IsMissionMode() {
		tools.GetCurrentMission().IncrementToolCalls()
	}
	if tools.IsMissionMode() {
		m := tools.GetCurrentMission()
		key := tc.FuncCall.Name + ":" + tc.FuncCall.Args
		if key == m.LastToolCall {
			m.SameToolCount++
		} else {
			m.LastToolCall = key
			m.SameToolCount = 1
		}
		if m.SameToolCount > 0 && m.SameToolCount%3 == 0 {
			m.PMGuidanceNeeded = true
			m.Log("Loop detected: %s repeated %d times", tc.FuncCall.Name, m.SameToolCount)
		}
	}
	if tools.IsMissionMode() {
		m := tools.GetCurrentMission()
		if m.PMGuidanceNeeded {
			m.PMGuidanceNeeded = false
			guidance := getPMGuidance(m)
			m.Log("PM check-in triggered at tool call %d", m.Checkpoint.ToolCallCount)
			chatBody.Messages = append(chatBody.Messages, models.RoleMsg{
				Role:    cfg.UserRole,
				Content: fmt.Sprintf("[PM Check-in]\n%s", guidance),
			})
		}
	}
	outputHandler.Writef("\n%s\n", formatToolOutputBlock(toolResponseMsg.GetText()))
	appendToolResponseMsg(tc, toolResponseMsg)
}

func appendToolResponseMsg(tc models.ToolCall, toolResponseMsg models.RoleMsg) {
	toolResponseMsg.ToolCallID = tc.ID
	chatBody.Messages = append(chatBody.Messages, toolResponseMsg)
}

// ensureToolCallShape gives malformed assistant tool calls safe defaults so the
// execution path and the API pairing logic see a stable shape.
func ensureToolCallShape(tc models.ToolCall) models.ToolCall {
	tc.ID = strings.TrimSpace(tc.ID)
	if tc.ID == "" {
		tc.ID = fmt.Sprintf("call_%d", time.Now().UnixNano())
	}
	if tc.Type == "" {
		tc.Type = "function"
	}
	if tc.FuncCall.Name == "" {
		tc.FuncCall.Name = "unknown"
	}
	return tc
}

const toolLoopGuardThreshold = 3

type toolLoopGuardState struct {
	lastKey string
	count   int
}

func (g *toolLoopGuardState) Reset() {
	g.lastKey = ""
	g.count = 0
}

func (g *toolLoopGuardState) shouldStop(calls []models.ToolCall) bool {
	key := toolBatchKey(calls)
	if key == "" {
		g.Reset()
		return false
	}
	if key == g.lastKey {
		g.count++
	} else {
		g.lastKey = key
		g.count = 1
	}
	return g.count >= toolLoopGuardThreshold
}

func toolBatchKey(calls []models.ToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	parts := make([]string, 0, len(calls))
	for _, tc := range calls {
		args := tc.FuncCall.Args
		// Missing/invalid arguments are often identical across retries; they
		// still count as a loop when the same tool name repeats.
		if _, err := convertJSONToMapStringString(args); err != nil {
			args = "<invalid>"
		}
		parts = append(parts, tc.FuncCall.Name+"|"+args)
	}
	sort.Strings(parts)
	return strings.Join(parts, "||")
}

// executeSingleToolCall executes the first (and only) tool call found in the message at msgIdx.
// It refuses messages with multiple tool calls and does nothing if there are none.
func executeSingleToolCall(msgIdx int) {
	if msgIdx < 0 || msgIdx >= len(chatBody.Messages) {
		showToast("error", "message not found")
		return
	}
	msg := chatBody.Messages[msgIdx]
	if len(msg.ToolCalls) == 0 {
		showToast("info", "no tool calls in this message")
		return
	}
	if len(msg.ToolCalls) > 1 {
		showToast("edit", "multiple tool calls not supported for direct execution")
		return
	}
	msg.ToolCalls[0] = ensureToolCallShape(msg.ToolCalls[0])
	executeOneToolCall(msg.ToolCalls[0])
	cleanChatBody()
	refreshChatDisplay()
	updateStatusLine()
	if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
		logger.Warn("failed to update storage", "error", err, "name", activeChatName)
	}
	enqueueChatRound(&models.ChatRoundReq{Role: cfg.AssistantRole})
}

// textToolProtocolEnabled reports whether the current endpoint is supposed to
// emit tool calls as __tool_call__ markers in the response text.
//
// Only the /completion transports are told to use that protocol: tools.ToolSysMsg
// (the guide that documents the markers) is appended from the completion FormMsg
// implementations, while chat transports get native `tools` schemas
// (BaseTools et al.). Scanning a chat response for the markers anyway is not
// harmless - they are plain text, so a model that merely *describes* the
// protocol (a fenced example of a call, as happens when it explains its own
// harness) gets obeyed, and a finished answer turns into a surprise tool
// execution followed by a tool result appended to a non-call message.
func textToolProtocolEnabled() bool {
	if chunkParser == nil {
		return false
	}
	return chunkParser.GetAPIType() == models.APITypeCompletion
}

// inFlightRequest is the cancel handle of the stream that is currently running.
// A pointer, so the clear path can tell "still mine" from "a newer round already
// took over" without comparing func values (whose %p is the code pointer, not
// the closure).
type inFlightRequest struct {
	cancel context.CancelFunc
}

// setInFlightCancel registers the cancel func of the request that is about to
// stream and returns the func that clears it again. Clearing only unhooks the
// entry if it is still the one that was installed.
func setInFlightCancel(cancel context.CancelFunc) func() {
	req := &inFlightRequest{cancel: cancel}
	inFlightReq.Store(req)
	return func() { inFlightReq.CompareAndSwap(req, nil) }
}

// cancelInFlightRequest aborts the streaming request, if any. Safe to call when
// nothing is streaming. This is what makes F6 responsive while the model has not
// produced its first token yet.
func cancelInFlightRequest() bool {
	req := inFlightReq.Load()
	if req == nil {
		return false
	}
	inFlightReq.CompareAndSwap(req, nil)
	req.cancel()
	return true
}

// findCall: adds chatRoundReq into the chatRoundChan and returns true if does
func findCall(msg, toolCall string) bool {
	var fc *models.FuncCall
	if toolCall != "" {
		// HTML-decode the tool call string to handle encoded characters like &lt; -> <=
		decodedToolCall := html.UnescapeString(toolCall)
		openAIToolMap, err := convertJSONToMapStringString(decodedToolCall)
		if err != nil {
			logger.Error("failed to unmarshal openai tool call", "call", decodedToolCall, "error", err)
			// Ensure lastToolCall.ID is set for the error response (already set from chunk)
			// Send error response to LLM so it can retry or handle the error
			toolResponseMsg := models.RoleMsg{
				Role:       cfg.ToolRole,
				Content:    fmt.Sprintf("Error processing tool call: %v. Please check the JSON format and try again.", err),
				ToolCallID: lastToolCall.ID, // Use the stored tool call ID
			}
			chatBody.Messages = append(chatBody.Messages, toolResponseMsg)
			// Clear the stored tool call ID after using it (no longer needed)
			// Trigger the assistant to continue processing with the error message
			crr := &models.ChatRoundReq{
				Role: cfg.AssistantRole,
			}
			// provoke next llm msg after failed tool call
			enqueueChatRound(crr)
			// chatRound("", cfg.AssistantRole, tv, false, false)
			return true
		}
		lastToolCall.Args = openAIToolMap
		fc = lastToolCall
		// NOTE: We do NOT override lastToolCall.ID from arguments.
		// The ID should come from the streaming response (chunk.ToolID) set earlier.
	} else {
		jsStr := models.ToolCallRE.FindString(msg)
		if jsStr == "" { // no tool call case
			return false
		}
		// A marker is only a tool call if this endpoint was given the text
		// protocol at all. On a native tool-calling endpoint the same regex
		// matches the model quoting the protocol, and executing what it merely
		// documented is how an answer becomes a stray tool result.
		if !textToolProtocolEnabled() {
			// chunkParser may be nil here, so do not read its type.
			logger.Debug("findCall: ignoring __tool_call__ marker on a native tool-calling endpoint",
				"link", cfg.CurrentAPI)
			return false
		}
		// Remove prefix/suffix with flexible whitespace handling
		jsStr = strings.TrimSpace(jsStr)
		jsStr = strings.TrimPrefix(jsStr, "__tool_call__")
		jsStr = strings.TrimSuffix(jsStr, "__tool_call__")
		jsStr = strings.TrimSpace(jsStr)
		// HTML-decode the JSON string to handle encoded characters like &lt; -> <=
		decodedJsStr := html.UnescapeString(jsStr)
		// Try to find valid JSON bounds (first { to last })
		start := strings.Index(decodedJsStr, "{")
		end := strings.LastIndex(decodedJsStr, "}")
		if start == -1 || end == -1 || end <= start {
			logger.Error("failed to find valid JSON in tool call", "json_string", decodedJsStr)
			toolResponseMsg := models.RoleMsg{
				Role:    cfg.ToolRole,
				Content: "Error processing tool call: no valid JSON found. Please check the JSON format.",
			}
			chatBody.Messages = append(chatBody.Messages, toolResponseMsg)
			crr := &models.ChatRoundReq{
				Role: cfg.AssistantRole,
			}
			enqueueChatRound(crr)
			return true
		}
		decodedJsStr = decodedJsStr[start : end+1]
		var err error
		fc, err = unmarshalFuncCall(decodedJsStr)
		if err != nil {
			logger.Error("failed to unmarshal tool call", "error", err, "json_string", decodedJsStr)
			// Send error response to LLM so it can retry or handle the error
			toolResponseMsg := models.RoleMsg{
				Role:    cfg.ToolRole,
				Content: fmt.Sprintf("Error processing tool call: %v. Please check the JSON format and try again.", err),
			}
			chatBody.Messages = append(chatBody.Messages, toolResponseMsg)
			logger.Debug("findCall: added tool error response", "role", toolResponseMsg.Role, "content_len", len(toolResponseMsg.Content), "message_count_after_add", len(chatBody.Messages))
			// Trigger the assistant to continue processing with the error message
			// chatRound("", cfg.AssistantRole, tv, false, false)
			crr := &models.ChatRoundReq{
				Role: cfg.AssistantRole,
			}
			// provoke next llm msg after failed tool call
			enqueueChatRound(crr)
			return true
		}
		// Update lastToolCall with parsed function call
		lastToolCall.ID = fc.ID
		lastToolCall.Name = fc.Name
		lastToolCall.Args = fc.Args
	}
	// we got here => last msg recognized as a tool call (correct or not)
	// Use the tool call ID from streaming response (lastToolCall.ID)
	// Don't generate random ID - the ID should match between assistant message and tool response
	lastMsgIdx := len(chatBody.Messages) - 1
	if lastMsgIdx < 0 {
		logger.Warn("findCall: no messages to update")
		return true
	}
	if lastToolCall.ID != "" {
		chatBody.Messages[lastMsgIdx].ToolCallID = lastToolCall.ID
	}
	// Store tool call info in the assistant message
	// Convert Args map to JSON string for storage
	chatBody.Messages[lastMsgIdx].ToolCall = &models.ToolCall{
		ID:   lastToolCall.ID,
		Type: "function",
		FuncCall: models.ToolCallFunction{
			Name: lastToolCall.Name,
			Args: mapToString(lastToolCall.Args),
		},
	}
	// Command policy (veto/confirm) is enforced inside the bash tool itself,
	// so there is no check to repeat here - see tools/dangerous.go.
	// Show tool call progress indicator before execution
	argsJSON, _ := json.Marshal(fc.Args)
	outputHandler.Writef("\n%s", formatToolCallLine(fc.Name, string(argsJSON), "yellow"))
	toolRunningMode.Store(true)
	resp, toolErr := tools.CallToolWithAgent(fc.Name, fc.Args)
	if toolErr != nil {
		logger.Debug("findCall: tool reported an error", "tool", fc.Name, "error", toolErr)
	}
	toolRunningMode.Store(false)
	toolMsg := string(resp)
	logger.Info("llm used a tool call", "tool_name", fc.Name, "too_args", fc.Args, "id", fc.ID, "tool_resp", toolMsg)
	// Create tool response message with the proper tool_call_id
	// Mark shell commands as always visible
	isShellCommand := fc.Name == "execute_command"
	var toolResponseMsg models.RoleMsg
	if strings.HasPrefix(strings.TrimSpace(toolMsg), `{"type":"multimodal_content"`) {
		multimodalResp := models.MultimodalToolResp{}
		if err := json.Unmarshal([]byte(toolMsg), &multimodalResp); err == nil && multimodalResp.Type == "multimodal_content" {
			var contentParts []any
			var textParts []string
			for _, part := range multimodalResp.Parts {
				switch part["type"] {
				case "text":
					textParts = append(textParts, part["text"])
					contentParts = append(contentParts, models.TextContentPart{Type: "text", Text: part["text"]})
				case "image_url":
					contentParts = append(contentParts, models.ImageContentPart{
						Type: "image_url",
						Path: part["path"],
						ImageURL: struct {
							URL string `json:"url"`
						}{URL: part["url"]},
					})
				}
			}
			toolResponseMsg = models.RoleMsg{
				Role:            cfg.ToolRole,
				ContentParts:    contentParts,
				HasContentParts: true,
				ToolCallID:      lastToolCall.ID,
				IsShellCommand:  isShellCommand,
				Content:         strings.Join(textParts, "\n"),
			}
		} else {
			toolResponseMsg = models.RoleMsg{
				Role:           cfg.ToolRole,
				Content:        toolMsg,
				ToolCallID:     lastToolCall.ID,
				IsShellCommand: isShellCommand,
			}
		}
	} else {
		imagePaths := extractImagesFromToolResponse(toolMsg)
		originalPath := extractOriginalImagePath(toolMsg)
		if len(imagePaths) > 0 || originalPath != "" {
			if len(imagePaths) == 0 {
				imagePaths = append(imagePaths, originalPath)
			}
			var contentParts []any
			contentParts = append(contentParts, models.TextContentPart{Type: "text", Text: toolMsg})
			for _, p := range imagePaths {
				displayPath := originalPath
				if displayPath == "" {
					displayPath = p
				}
				imageURL, err := models.CreateImageURLFromPath(displayPath)
				if err != nil {
					logger.Error("failed to create image URL from tool response",
						"error", err, "path", displayPath)
					continue
				}
				contentParts = append(contentParts, models.ImageContentPart{
					Type: "image_url",
					Path: displayPath,
					ImageURL: struct {
						URL string `json:"url"`
					}{URL: imageURL},
				})

			}
			if len(contentParts) > 0 {
				toolResponseMsg = models.RoleMsg{
					Role:            cfg.ToolRole,
					Content:         toolMsg,
					ContentParts:    contentParts,
					HasContentParts: true,
					ToolCallID:      lastToolCall.ID,
					IsShellCommand:  isShellCommand,
				}
			} else {
				toolResponseMsg = models.RoleMsg{
					Role:           cfg.ToolRole,
					Content:        toolMsg,
					ToolCallID:     lastToolCall.ID,
					IsShellCommand: isShellCommand,
				}
			}
		} else {
			toolResponseMsg = models.RoleMsg{
				Role:           cfg.ToolRole,
				Content:        toolMsg,
				ToolCallID:     lastToolCall.ID,
				IsShellCommand: isShellCommand,
			}
		}
	}
	outputHandler.Writef("\n%s\n", formatToolOutputBlock(toolResponseMsg.GetText()))
	chatBody.Messages = append(chatBody.Messages, toolResponseMsg)
	// Clear the stored tool call ID after using it
	lastToolCall.ID = ""
	// Trigger the assistant to continue processing with the new tool response
	// by calling chatRound with empty content to continue the assistant's response
	crr := &models.ChatRoundReq{
		Role: cfg.AssistantRole,
	}
	enqueueChatRound(crr)
	return true
}

func chatToTextSlice(messages []models.RoleMsg, showSys bool) []string {
	// When hidden, collect tool count and a compact preview, otherwise build
	// full result.
	if !toolModeShown.Load() {
		var toolBlockCount int
		var preview toolChainPreview
		var result []string
		flush := func() {
			if toolBlockCount == 0 {
				return
			}
			result = append(result, formatToolChainSummary(toolBlockCount, preview))
			toolBlockCount = 0
			preview = toolChainPreview{}
		}
		for i := range messages {
			// Skip system msg when showSys is false (silently, no flush)
			if !showSys && messages[i].Role == "system" {
				continue
			}
			hasToolCalls := len(messages[i].ToolCalls) > 0
			isToolCall := (messages[i].Role == cfg.AssistantRole && messages[i].ToolCall != nil && messages[i].ToolCall.ID != "") || hasToolCalls
			isToolResp := (messages[i].Role == cfg.ToolRole || messages[i].Role == "tool") && !messages[i].IsShellCommand
			// Automatic date/time markers are tool-role notices but are part
			// of the visible transcript: never fold them into the tool summary.
			if messages[i].IsTimeStamp {
				flush()
				result = append(result, MsgToText(i, &messages[i]))
				continue
			}
			if isToolCall || isToolResp {
				toolBlockCount++
				if isToolCall {
					recordToolCallPreview(&preview, &messages[i])
				}
				if isToolResp {
					preview.recordOutput(messages[i].GetText())
				}
				continue
			}
			// Current message is not a tool message - flush any pending block summary
			flush()
			result = append(result, MsgToText(i, &messages[i]))
		}
		// Flush any remaining block at the end
		flush()
		return result
	}
	// Expanded mode - show tool calls as compact Maki-style rows, with each
	// matching tool response rendered under its call instead of as a separate
	// role message with raw JSON arguments and ids.
	responses := map[string]models.RoleMsg{}
	callIDs := map[string]bool{}
	for i := range messages {
		m := &messages[i]
		if (m.Role == cfg.ToolRole || m.Role == "tool") && !m.IsShellCommand && m.ToolCallID != "" {
			responses[m.ToolCallID] = *m
		}
		if m.Role == cfg.AssistantRole {
			if m.ToolCall != nil && m.ToolCall.ID != "" {
				callIDs[m.ToolCall.ID] = true
			}
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					callIDs[tc.ID] = true
				}
			}
		}
	}
	resp := make([]string, len(messages))
	for i := range messages {
		m := &messages[i]
		icon := fmt.Sprintf("[-:-:b](%d) <%s>:[-:-:-]", i, m.Role)
		hasCalls := m.ToolCall != nil || len(m.ToolCalls) > 0
		if m.Role == cfg.AssistantRole && hasCalls {
			var parts []string
			if text := strings.TrimSpace(m.GetText()); text != "" {
				parts = append(parts, icon+"\n"+text)
			}
			appendCall := func(tc models.ToolCall) {
				if tc.FuncCall.Name == "" && tc.FuncCall.Args == "" {
					return
				}
				color := "green"
				paired := false
				var out string
				if tc.ID != "" {
					if r, ok := responses[tc.ID]; ok {
						paired = true
						out = r.GetText()
						if toolOutputIsError(out) {
							color = "red"
						}
					}
				}
				parts = append(parts, formatToolCallLine(tc.FuncCall.Name, tc.FuncCall.Args, color))
				if paired {
					parts = append(parts, formatToolOutputBlock(out))
				}
			}
			if m.ToolCall != nil {
				appendCall(*m.ToolCall)
			}
			for _, tc := range m.ToolCalls {
				appendCall(tc)
			}
			if len(parts) == 0 {
				resp[i] = MsgToText(i, m)
			} else {
				resp[i] = strings.Join(parts, "\n")
			}
			continue
		}
		if m.Role == cfg.ToolRole || m.Role == "tool" {
			if !m.IsShellCommand && m.ToolCallID != "" && callIDs[m.ToolCallID] {
				// Already rendered under its tool call above.
				resp[i] = ""
				continue
			}
			if !m.IsShellCommand {
				color := "green"
				if toolOutputIsError(m.GetText()) {
					color = "red"
				}
				resp[i] = fmt.Sprintf("[%s]●[-:-:-] [turquoise::b]%s>[-:-:-]\n%s",
					color, tview.Escape(cfg.ToolRole), formatToolOutputBlock(m.GetText()))
				continue
			}
			resp[i] = MsgToText(i, m)
			continue
		}
		if !showSys && m.Role == "system" {
			continue
		}
		resp[i] = MsgToText(i, m)
	}
	return resp
}

type toolChainPreview struct {
	hasCall   bool
	name      string
	args      string
	hasOutput bool
	output    string
}

func (p *toolChainPreview) recordCall(name, args string) {
	if name == "" && args == "" {
		return
	}
	p.hasCall = true
	p.name = name
	p.args = args
}

func (p *toolChainPreview) recordOutput(text string) {
	p.hasOutput = true
	p.output = text
}

// recordToolCallPreview keeps the last call in the block, which is the one the
// user is most likely watching for while the chain is hiding.
func recordToolCallPreview(preview *toolChainPreview, m *models.RoleMsg) {
	if len(m.ToolCalls) > 0 {
		for _, tc := range m.ToolCalls {
			preview.recordCall(tc.FuncCall.Name, tc.FuncCall.Args)
		}
		return
	}
	if m.ToolCall != nil {
		preview.recordCall(m.ToolCall.FuncCall.Name, m.ToolCall.FuncCall.Args)
	}
}

func formatToolChainSummary(count int, preview toolChainPreview) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[yellow::i]~~%d tool calls and responses~~[-:-:-] [gray](Ctrl+T to show)[-]", count)
	if preview.hasCall {
		name := preview.name
		if name == "" {
			name = "(unknown)"
		}
		b.WriteString("\n  ")
		b.WriteString(formatToolCallLine(name, preview.args, "green"))
		if preview.hasOutput {
			out := strings.TrimSpace(preview.output)
			if out == "" {
				b.WriteString("\n  [gray]│[-:-:-] (empty)")
			} else {
				b.WriteString("\n  [gray]│[-:-:-] ")
				b.WriteString(previewText(out, 80))
			}
		}
	} else if preview.hasOutput {
		out := strings.TrimSpace(preview.output)
		if out == "" {
			b.WriteString("\n  [gray]│[-:-:-] (empty)")
		} else {
			b.WriteString("\n  [gray]│[-:-:-] ")
			b.WriteString(previewText(out, 80))
		}
	}
	b.WriteString("\n")
	return b.String()
}

// previewText flattens whitespace and truncates by runes so a preview never
// breaks UTF-8 or injects tview color tags.
func previewText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit]) + "…"
	}
	return tview.Escape(text)
}

// toolArgsSummary turns a tool's raw JSON arguments into the compact summary
// shown next to its name (e.g. the bash command text rather than a JSON blob).
func toolArgsSummary(argsJSON string) string {
	argsJSON = strings.TrimSpace(argsJSON)
	if argsJSON == "" || argsJSON == "{}" {
		return ""
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return previewText(argsJSON, 100)
	}
	if cmd, ok := raw["command"].(string); ok && strings.TrimSpace(cmd) != "" {
		return previewText(cmd, 100)
	}
	if len(raw) == 1 {
		for _, v := range raw {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return previewText(s, 100)
			}
		}
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		var value string
		switch v := raw[k].(type) {
		case string:
			value = v
		default:
			b, err := json.Marshal(v)
			if err != nil {
				value = fmt.Sprintf("%v", v)
			} else {
				value = string(b)
			}
		}
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		parts = append(parts, k+"="+value)
	}
	return previewText(strings.Join(parts, " "), 120)
}

// formatToolCallLine renders one tool call as a single clean row:
// a status dot, the tool name, and a compact argument summary.
func formatToolCallLine(name, argsJSON, markerColor string) string {
	if name == "" {
		name = "tool"
	}
	line := fmt.Sprintf("[%s]●[-:-:-] [turquoise::b]%s>[-:-:-]", markerColor, tview.Escape(name))
	if summary := toolArgsSummary(argsJSON); summary != "" {
		line += " " + summary
	}
	return line
}

func toolOutputIsError(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return strings.HasPrefix(lower, "[tool_error") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "tool error")
}

// formatToolOutputBlock renders tool output under its call with a quiet gutter.
func formatToolOutputBlock(content string) string {
	content = strings.TrimRight(content, "\n")
	if strings.TrimSpace(content) == "" {
		return "  [gray]│ (empty)[-:-:-]"
	}
	lines := strings.Split(content, "\n")
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("  [gray]│[-:-:-]")
		if line != "" {
			b.WriteByte(' ')
			b.WriteString(line)
		}
	}
	return b.String()
}

func chatToText(messages []models.RoleMsg, showSys bool) string {
	s := chatToTextSlice(messages, showSys)
	parts := make([]string, 0, len(s))
	for _, part := range s {
		if strings.TrimSpace(part) == "" {
			continue
		}
		parts = append(parts, part)
	}
	text := strings.Join(parts, "\n")
	text = strings.ReplaceAll(text, "</think>", "</think>\n")
	// Collapse thinking blocks if enabled
	if thinkingCollapsed {
		text = models.ThinkRE.ReplaceAllStringFunc(text, func(match string) string {
			// Extract content between <think> and </think>
			start := len("<think>")
			end := len(match) - len("</think>")
			if start < end && start < len(match) {
				content := match[start:end]
				return fmt.Sprintf("[yellow::i][thinking... (%d chars) (press Alt+T to expand)][-:-:-]", len(content))
			}
			return "[yellow::i][thinking... (press Alt+T to expand)][-:-:-]"
		})
		// Handle incomplete thinking blocks (during streaming when </think> hasn't arrived yet)
		if strings.Contains(text, "<think>") && !strings.Contains(text, "</think>") {
			// Find the incomplete thinking block and replace it
			startIdx := strings.Index(text, "<think>")
			if startIdx != -1 {
				content := text[startIdx+len("<think>"):]
				placeholder := fmt.Sprintf(
					"[yellow::i][thinking... (%d chars) (press Alt+T to expand)][-:-:-]",
					len(content))
				text = text[:startIdx] + placeholder
			}
		}
	}
	return text
}

func addNewChat(chatName string) {
	id, err := store.ChatGetMaxID()
	if err != nil {
		logger.Error("failed to get max chat id from db;", "id:", id)
		// INFO: will rewrite first chat
	}
	cardID := currentCardID
	if cardID == "" {
		cardID = roleToID[cfg.AssistantRole]
	}
	chat := &models.Chat{
		ID:        id + 1,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Agent:     cardID,
		Cwd:       currentWorkDir(),
	}
	if chatName == "" {
		chatName = fmt.Sprintf("%d_%s", chat.ID, cfg.AssistantRole)
	}
	chat.Name = chatName
	chatMap[chat.Name] = chat
	activeChatName = chat.Name
}

func applyCharCard(cc *models.CharCard, loadHistory bool) {
	cfg.AssistantRole = cc.Role
	currentCardID = cc.ID
	var history []models.RoleMsg
	var err error
	if loadHistory {
		history, err = loadChatByCardIDInDir(cc.ID, cc.Role, currentWorkDir())
	}
	if !loadHistory || err != nil {
		history = []models.RoleMsg{
			{Role: "system", Content: cc.SysPrompt},
			{Role: cfg.AssistantRole, Content: cc.FirstMsg},
		}
		if loadHistory {
			logger.Warn("failed to load last agent chat in current dir; starting new chat", "agent", cc.Role, "dir", currentWorkDir(), "err", err)
		}
		addNewChat("")
	}
	chatBody.Messages = history
}

func charToStart(agentName string, keepSysP bool) bool {
	cc := GetCardByRole(agentName)
	if cc == nil {
		return false
	}
	applyCharCard(cc, keepSysP)
	return true
}

func updateModelLists() {
	var err error
	if cfg.OpenRouterToken != "" {
		ORFreeModels, err = fetchORModels(true)
		if err != nil {
			logger.Warn("failed to fetch or models", "error", err)
		}
	}
	if cfg.OpenCodeGoToken != "" {
		ocModels, ocErr := fetchOpenCodeGoModels()
		if ocErr != nil {
			logger.Warn("failed to fetch opencode go models", "error", ocErr)
		} else {
			OpenCodeGoModels = ocModels
		}
	}
	// if llama.cpp started after gf-lt?
	ml, err := fetchLCPModelsWithLoadStatus()
	if err != nil {
		logger.Warn("failed to fetch llama.cpp models", "error", err)
	}
	localModelsMu.Lock()
	LocalModels = ml
	localModelsMu.Unlock()
	// pick a default OpenCode Go model when -model was not given explicitly
	if isOpenCodeGoAPI(cfg.CurrentAPI) && len(OpenCodeGoModels) > 0 &&
		(chatBody.Model == "" || chatBody.Model == "auto") {
		if cfg.OpenCodeGoModel != "" {
			chatBody.Model = cfg.OpenCodeGoModel
		} else {
			chatBody.Model = OpenCodeGoModels[0]
		}
		cfg.CurrentModel = chatBody.Model
		updateStatusLine()
	}
	// set already loaded model in llama.cpp
	if !isLocalLlamacpp() {
		return
	}
	localModelsMu.Lock()
	defer localModelsMu.Unlock()
	for i := range LocalModels {
		if strings.Contains(LocalModels[i], models.LoadedMark) {
			m := strings.TrimPrefix(LocalModels[i], models.LoadedMark)
			cfg.CurrentModel = m
			chatBody.Model = m
			cachedModelColor.Store("green")
			updateStatusLine()
			UpdateToolCapabilities()
			if !cfg.CLIMode {
				app.Draw() // raw?
			}
			return
		}
	}
}

func refreshLocalModelsIfEmpty() {
	localModelsMu.RLock()
	if len(LocalModels) > 0 {
		localModelsMu.RUnlock()
		return
	}
	localModelsMu.RUnlock()
	// try to fetch
	models, err := fetchLCPModels()
	if err != nil {
		logger.Warn("failed to fetch llama.cpp models", "error", err)
		return
	}
	localModelsMu.Lock()
	LocalModels = models
	localModelsMu.Unlock()
}

func startNewCLIChat() []models.RoleMsg {
	id, err := store.ChatGetMaxID()
	if err != nil {
		logger.Error("failed to get chat id", "error", err)
	}
	id++
	charToStart(cfg.AssistantRole, false)
	cardID := currentCardID
	if cardID == "" {
		cardID = cfg.AssistantRole
	}
	newChat := &models.Chat{
		ID:        id,
		Name:      fmt.Sprintf("%d_%s", id, cfg.AssistantRole),
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Msgs:      "",
		Agent:     cardID,
		Cwd:       currentWorkDir(),
	}
	activeChatName = newChat.Name
	chatMap[newChat.Name] = newChat
	cliPrevOutput = ""
	// charToStart above set [system, firstMsg] from the card; keep it for card
	// chats. The default assistant has no card, so its history stays empty and
	// grows from the first round.
	if currentCardID == "" {
		chatBody.Messages = nil
	}
	return chatBody.Messages
}

func startNewCLIErrors() []models.RoleMsg {
	return startNewCLIChat()
}

func summarizeAndStartNewChat() {
	if len(chatBody.Messages) == 0 {
		showToast("info", "No chat history to summarize")
		return
	}
	showToast("info", "Summarizing chat history...")
	toolRunningMode.Store(true)
	defer toolRunningMode.Store(false)
	arg := map[string]string{
		"chat": chatToText(chatBody.Messages, false),
	}
	// Call the summarize_chat tool via agent
	summaryBytes, _ := tools.CallToolWithAgent("summarize_chat", arg)
	summary := string(summaryBytes)
	if summary == "" {
		showToast("error", "Failed to generate summary")
		return
	}
	// Start a new chat
	startNewChat(true)
	// Inject summary as a tool call response
	toolMsg := models.RoleMsg{
		Role:       cfg.ToolRole,
		Content:    summary,
		ToolCallID: "",
	}
	chatBody.Messages = append(chatBody.Messages, toolMsg)
	// Update UI
	if !cfg.CLIMode {
		textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
		colorText()
	}
	// Update storage
	if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
		logger.Warn("failed to update storage after injecting summary", "error", err)
	}
	showToast("info", "Chat summarized and new chat started with summary as tool response")
}

func init() {
	// ctx, cancel := context.WithCancel(context.Background())
	var err error
	cfgPath := config.ResolveConfigPath(os.Args[1:])
	if cfgPath == "" {
		fmt.Println("config not found: pass -config <path> or set " + config.EnvConfigPath + "=<path>")
		cancel()
		os.Exit(1)
		return
	}
	configPath = cfgPath
	cfg, err = config.LoadConfig(cfgPath)
	if err != nil {
		fmt.Printf("failed to load config %s: %v\n", cfgPath, err)
		cancel()
		os.Exit(1)
		return
	}
	exportDir = cfg.ExportDir
	defaultImage = path.Join(cfg.SysDir, "llama.png")
	defaultStarter = []models.RoleMsg{
		{Role: "system", Content: models.BasicSysMsg},
		{Role: cfg.AssistantRole, Content: models.DefaultFirstMsg},
	}
	logfile, err := os.OpenFile(cfg.LogFile,
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		slog.Error("failed to open log file", "error", err, "filename", cfg.LogFile)
		cancel()
		os.Exit(1)
		return
	}
	// load cards
	sysMap[basicCard.ID] = basicCard
	roleToID["assistant"] = basicCard.ID
	basicCard.Role = cfg.AssistantRole
	logLevel.Set(slog.LevelInfo)
	logger = slog.New(slog.NewTextHandler(logfile, &slog.HandlerOptions{Level: logLevel}))
	store = storage.NewProviderSQL(cfg.DBPATH, logger)
	if store == nil {
		cancel()
		os.Exit(1)
		return
	}
	ragger, err = rag.New(logger, store, cfg)
	if err != nil {
		logger.Error("failed to create RAG", "error", err)
	}
	if ragger != nil && ragger.FallbackMessage() != "" && app != nil {
		showToast("RAG", "ONNX unavailable, using API: "+ragger.FallbackMessage())
	}
	// https://github.com/coreydaley/ggerganov-llama.cpp/blob/master/examples/server/README.md
	// load all chats in memory
	if _, err := loadHistoryChats(); err != nil {
		logger.Error("failed to load chat", "error", err)
		cancel()
		os.Exit(1)
		return
	}
	// load file cards into sysMap/roleToID before resolving chat agent hashes
	if _, err := initSysCards(); err != nil {
		logger.Error("failed to init sys cards", "error", err)
	}
	lastToolCall = &models.FuncCall{}
	var lastChat []models.RoleMsg
	if cfg.CLIMode {
		lastChat = startNewCLIErrors()
	} else {
		lastChat = loadOldChatOrGetNew()
	}
	chatBody = &models.ChatBody{
		Model:    cfg.CurrentModel,
		Stream:   true,
		Messages: lastChat,
	}
	choseChunkParser()
	httpClient = createClient(time.Second * 90)
	orator = NewOrator(logger, cfg)
	asr = NewSTT(logger, cfg)
	if cfg.PlaywrightEnabled {
		go func() {
			if err := tools.CheckPlaywright(); err != nil {
				if err := tools.InstallPW(); err != nil {
					logger.Error("failed to install playwright", "error", err)
					cancel()
					os.Exit(1)
					return
				}
				if err := tools.CheckPlaywright(); err != nil {
					logger.Error("failed to run playwright", "error", err)
					cancel()
					os.Exit(1)
					return
				}
			}
		}()
	}
	// atomic default values
	cachedModelColor.Store("orange")
	go chatWatcher(ctx)
	go startProactiveTicker(ctx)
}
