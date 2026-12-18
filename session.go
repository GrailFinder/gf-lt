package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"gf-lt/models"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

var (
	chatMap = make(map[string]*models.Chat)
)

// currentWorkDir is the directory a chat counts as "started in": the process
// working directory, falling back to the configured picker root.
func currentWorkDir() string {
	if wd, err := os.Getwd(); err == nil && wd != "" {
		return wd
	}
	if cfg != nil {
		return cfg.FilePickerDir
	}
	return ""
}

func historyToSJSON(msgs []models.RoleMsg) (string, error) {
	data, err := json.Marshal(msgs)
	if err != nil {
		return "", err
	}
	if data == nil {
		return "", errors.New("nil data")
	}
	return string(data), nil
}

// onChatLoaded rewrites loaded history before it enters chatBody. Time stamps
// always belong to the tool role — they are environment notices, not something
// the user said and not her own turn (an assistant stamp would pair with her
// previous message, or trigger prefill). General per-message markers are kept
// verbatim; legacy nudge markers also get the old cleanup: runs of stamps from
// failed nudges collapse to the newest, and a trailing stamp is dropped.
// Idempotent.
func onChatLoaded(msgs []models.RoleMsg) []models.RoleMsg {
	out := make([]models.RoleMsg, 0, len(msgs))
	for i := range msgs {
		m := msgs[i]
		// General per-message timestamp markers are part of the transcript and
		// are kept exactly as stored. Only legacy nudge markers get the
		// collapse/cleanup treatment below.
		if m.IsTimeStamp {
			m.Role = cfg.ToolRole
			out = append(out, m)
			continue
		}
		if isNudgeStamp(&m) {
			m.Role = cfg.ToolRole
			if n := len(out); n > 0 &&
				out[n-1].Role == cfg.ToolRole && isNudgeStamp(&out[n-1]) {
				out[n-1] = m // consecutive stamps: keep the newest
				continue
			}
		}
		out = append(out, m)
	}
	if n := len(out); n > 0 &&
		out[n-1].Role == cfg.ToolRole && isNudgeStamp(&out[n-1]) {
		out = out[:n-1] // a stamp with no turn after it is a leftover
	}
	// A stamp followed by an assistant message that is nothing but a think
	// block is a nudge attempt that never produced a message (the model was
	// down or answered with an empty turn). It carries no conversation, and
	// keeping it would make the next attempt stack another thought on top of a
	// restart's worth of them.
	for len(out) >= 2 {
		prev, last := out[len(out)-2], out[len(out)-1]
		thinkingOnly := last.Role == cfg.AssistantRole &&
			strings.TrimSpace(models.ThinkRE.ReplaceAllString(last.GetText(), "")) == ""
		if !thinkingOnly || prev.Role != cfg.ToolRole || !isNudgeStamp(&prev) {
			break
		}
		out = out[:len(out)-2]
	}
	return out
}

func exportChat() error {
	data, err := json.MarshalIndent(chatBody.Messages, "", "  ")
	if err != nil {
		return err
	}
	// Ensure the export directory exists
	if err := os.MkdirAll(exportDir, 0755); err != nil {
		return fmt.Errorf("failed to create export directory %s: %w", exportDir, err)
	}
	fp := path.Join(exportDir, activeChatName+".json")
	return os.WriteFile(fp, data, 0666)
}

func importChat(filename string) error {
	data, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	messages := []models.RoleMsg{}
	if err := json.Unmarshal(data, &messages); err != nil {
		return err
	}
	if len(messages) == 0 {
		return errors.New("imported chat has no messages")
	}
	activeChatName = filepath.Base(filename)
	if _, ok := chatMap[activeChatName]; !ok {
		addNewChat(activeChatName)
	}
	chatBody.Messages = messages
	// Pick the assistant role the same way the old code intended, but tolerate
	// chats that only have a system message or lack a usable third message.
	assistantRole := ""
	if len(messages) > 1 {
		assistantRole = messages[1].Role
	}
	if assistantRole == cfg.UserRole && len(messages) > 2 {
		assistantRole = messages[2].Role
	}
	if assistantRole != "" && assistantRole != cfg.UserRole {
		cfg.AssistantRole = assistantRole
	}
	return nil
}

func updateStorageChat(name string, msgs []models.RoleMsg) error {
	var err error
	chat, ok := chatMap[name]
	if !ok {
		err = fmt.Errorf("failed to find active chat; map:%v; key:%s", chatMap, name)
		logger.Error("failed to find active chat", "map", chatMap, "key", name)
		return err
	}
	chat.Msgs, err = historyToSJSON(msgs)
	if err != nil {
		return err
	}
	// Backfill legacy chats that were created before the cwd column existed:
	// the dir they are first resumed in becomes their starting dir.
	if chat.Cwd == "" {
		chat.Cwd = currentWorkDir()
	}
	chat.UpdatedAt = time.Now()
	// if new chat will create id
	_, err = store.UpsertChat(chat)
	return err
}

func loadHistoryChats() ([]string, error) {
	chats, err := store.ListChats()
	if err != nil {
		return nil, err
	}
	resp := make([]string, len(chats))
	for i, chat := range chats {
		if chat.Name == "" {
			if c, ok := sysMap[chat.Agent]; ok {
				chat.Name = fmt.Sprintf("%d_%v", chat.ID, c.Role)
			} else {
				chat.Name = fmt.Sprintf("%d_%v", chat.ID, chat.Agent)
			}
		}
		resp[i] = chat.Name
		chatMap[chat.Name] = &chat
	}
	return resp, nil
}

func loadHistoryChat(chatName string) ([]models.RoleMsg, error) {
	chat, ok := chatMap[chatName]
	if !ok {
		err := errors.New("failed to read chat")
		logger.Error("failed to read chat", "name", chatName)
		return nil, err
	}
	activeChatName = chatName
	if c, ok := sysMap[chat.Agent]; ok {
		cfg.AssistantRole = c.Role
	} else {
		return nil, fmt.Errorf("card not found for agent: %s", chat.Agent)
	}
	history, err := chat.ToHistory()
	if err != nil {
		return nil, err
	}
	history = onChatLoaded(history)
	return history, nil
}

func loadAgentsLastChat(agent string) ([]models.RoleMsg, error) {
	chat, err := store.GetLastChatByAgent(agent)
	if err != nil {
		return nil, err
	}
	history, err := chat.ToHistory()
	if err != nil {
		return nil, err
	}
	history = onChatLoaded(history)
	if chat.Name == "" {
		logger.Warn("empty chat name", "id", chat.ID)
		chat.Name = fmt.Sprintf("%s_%d", chat.Agent, chat.ID)
	}
	chatMap[chat.Name] = chat
	activeChatName = chat.Name
	return history, nil
}

func loadChatByCardID(cardID, role string) ([]models.RoleMsg, error) {
	return loadChatByCardIDInDir(cardID, role, "")
}

// loadChatByCardIDInDir returns the newest chat for cardID started in cwd.
// When cwd is empty the directory filter is skipped (legacy behaviour).
func loadChatByCardIDInDir(cardID, role, cwd string) ([]models.RoleMsg, error) {
	var chat *models.Chat
	var err error
	if cwd == "" {
		chat, err = store.GetLastChatByAgent(cardID)
	} else {
		chat, err = store.GetLastChatByAgentAndCwd(cardID, cwd)
	}
	if err != nil {
		return nil, err
	}
	history, err := chat.ToHistory()
	if err != nil {
		return nil, err
	}
	history = onChatLoaded(history)
	if chat.Name == "" {
		logger.Warn("empty chat name", "id", chat.ID)
		chat.Name = fmt.Sprintf("%s_%d", role, chat.ID)
	}
	chatMap[chat.Name] = chat
	activeChatName = chat.Name
	return history, nil
}

func loadOldChatOrGetNew() []models.RoleMsg {
	// find last chat started in the current directory
	var chat *models.Chat
	var err error
	if cwd := currentWorkDir(); cwd != "" {
		chat, err = store.GetLastChatByCwd(cwd)
	} else {
		chat, err = store.GetLastChat()
	}
	if err != nil {
		logger.Warn("failed to load history chat", "error", err)
		maxID, err := store.ChatGetMaxID()
		if err != nil {
			logger.Error("failed to fetch max chat id", "error", err)
		}
		maxID++
		cardID := currentCardID
		if cardID == "" {
			cardID = roleToID[cfg.AssistantRole]
		}
		chat := &models.Chat{
			ID:        maxID,
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
			Agent:     cardID,
			Cwd:       currentWorkDir(),
		}
		if c, ok := sysMap[cardID]; ok {
			chat.Name = fmt.Sprintf("%s_%v", c.Role, chat.ID)
		} else {
			chat.Name = fmt.Sprintf("%s_%v", cardID, chat.ID)
		}
		activeChatName = chat.Name
		chatMap[chat.Name] = chat
		return defaultStarter
	}
	history, err := chat.ToHistory()
	if err != nil {
		logger.Warn("failed to load history chat", "error", err)
		activeChatName = chat.Name
		chatMap[chat.Name] = chat
		return defaultStarter
	}
	chatMap[chat.Name] = chat
	activeChatName = chat.Name
	if c, ok := sysMap[chat.Agent]; ok {
		cfg.AssistantRole = c.Role
	} else {
		logger.Warn("failed to load history chat", "error", "card not found for agent: "+chat.Agent)
		return defaultStarter
	}
	return history
}

func copyToClipboard(text string) error {
	var cmd *exec.Cmd
	if _, err := exec.LookPath("xclip"); err == nil {
		cmd = exec.Command("xclip", "-selection", "clipboard")
	} else if _, err := exec.LookPath("wl-copy"); err == nil {
		cmd = exec.Command("wl-copy")
	} else {
		return errors.New("no clipboard tool found (install xclip or wl-clipboard)")
	}
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run()
}

func readFromClipboard() (string, error) {
	var cmd *exec.Cmd
	if _, err := exec.LookPath("xclip"); err == nil {
		cmd = exec.Command("xclip", "-selection", "clipboard", "-out")
	} else if _, err := exec.LookPath("wl-paste"); err == nil {
		cmd = exec.Command("wl-paste")
	} else {
		return "", errors.New("no clipboard tool found (install xclip or wl-clipboard)")
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// dumpDirPath resolves the request dump directory next to the loaded config,
// so failed requests do not create a dumps/ folder in whatever project the
// process happens to be running in.
func dumpDirPath() string {
	if cfg != nil && cfg.ConfigDir != "" {
		return filepath.Join(cfg.ConfigDir, "dumps")
	}
	return "dumps"
}

func dumpRequestToFile(api string, body []byte, token string, statusCode int) {
	dumpDir := dumpDirPath()
	if err := os.MkdirAll(dumpDir, 0755); err != nil {
		logger.Warn("failed to create dumps directory", "error", err)
		return
	}
	timestamp := time.Now().Format("20060102_150405")
	bodyFilename := filepath.Join(dumpDir, fmt.Sprintf("request_%s_%d_body.json", timestamp, statusCode))
	curlFilename := filepath.Join(dumpDir, fmt.Sprintf("request_%s_%d.curl", timestamp, statusCode))
	if err := os.WriteFile(bodyFilename, body, 0644); err != nil {
		logger.Warn("failed to write request body dump", "error", err, "filename", bodyFilename)
		return
	}
	var authPart string
	if token != "" {
		redacted := token
		if len(token) > 16 {
			redacted = token[:8] + "..." + token[len(token)-4:]
		}
		authPart = fmt.Sprintf(`-H "Authorization: Bearer %s"`, redacted)
	}
	curlCmd := fmt.Sprintf(`curl -X POST "%s" \
  -H "Content-Type: application/json" \
  %s \
  --data-binary @%s`,
		api, authPart, bodyFilename)
	if err := os.WriteFile(curlFilename, []byte(curlCmd), 0644); err != nil {
		logger.Warn("failed to write request dump", "error", err, "filename", curlFilename)
		return
	}
	logger.Info("request dump saved", "curl_file", curlFilename, "body_file", bodyFilename, "status", statusCode)
}
