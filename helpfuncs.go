package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gf-lt/models"
	"gf-lt/pngmeta"
	"gf-lt/tools"
	"image"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/nfnt/resize"
	"github.com/rivo/tview"
	"gitlab.com/diamondburned/ueberzug-go"
)

// Cached model color - updated by background goroutine
// var cachedModelColor string = "orange"
var cachedModelColor atomic.Value

// startModelColorUpdater starts a background goroutine that periodically updates
// the cached model color. Only runs HTTP requests for local llama.cpp APIs.
func startModelColorUpdater() {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		// Initial check
		updateCachedModelColor()
		for range ticker.C {
			updateCachedModelColor()
		}
	}()
}

// updateCachedModelColor updates the global cachedModelColor variable
func updateCachedModelColor() {
	if !isLocalLlamacpp() {
		cachedModelColor.Store("orange")
		return
	}
	// Check if model is loaded
	loaded, err := isModelLoaded(chatBody.Model)
	if err != nil {
		// On error, assume not loaded (red)
		cachedModelColor.Store("red")
		return
	}
	if loaded {
		cachedModelColor.Store("green")
	} else {
		cachedModelColor.Store("red")
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > unicode.MaxASCII {
			return false
		}
	}
	return true
}

func mapToString[V any](m map[string]V) string {
	rs := strings.Builder{}
	for k, v := range m {
		fmt.Fprintf(&rs, "%v: %v\n", k, v)
	}
	return rs.String()
}

// stripThinkingFromMsg returns a view of msg with thinking blocks removed, for
// use when building an LLM request. It never mutates msg: whether thinking is
// kept in chat history is a separate concern (cfg.StoreThinking).
func stripThinkingFromMsg(msg *models.RoleMsg) *models.RoleMsg {
	if !cfg.StripThinkingFromAPI {
		return msg
	}
	return withoutThinking(msg)
}

// withoutThinking returns a copy of msg with <think> blocks removed from its
// text content. User, tool and system messages are returned untouched, as they
// may legitimately contain thinking examples. The input is not modified.
func withoutThinking(msg *models.RoleMsg) *models.RoleMsg {
	// Skip user, tool, they might contain thinking and system messages - examples
	if msg.Role == cfg.UserRole || msg.Role == cfg.ToolRole || msg.Role == "system" {
		return msg
	}
	msgText := msg.GetText()
	if !models.ThinkRE.MatchString(msgText) {
		return msg
	}
	cleanedText := strings.TrimSpace(models.ThinkRE.ReplaceAllString(msgText, ""))
	clone := msg.Copy()
	clone.SetText(cleanedText)
	return &clone
}

// refreshChatDisplay updates the chat display based on current character view
// It filters messages for the character the user is currently "writing as"
// and updates the textView with the filtered conversation
func refreshChatDisplay() {
	if cfg.CLIMode {
		return
	}
	// Determine which character's view to show
	viewingAs := cfg.UserRole
	if cfg.WriteNextMsgAs != "" {
		viewingAs = cfg.WriteNextMsgAs
	}
	// Filter messages for this character
	filteredMessages := filterMessagesForCharacter(chatBody.Messages, viewingAs)
	displayText := chatToText(filteredMessages, cfg.ShowSys)
	textView.SetText(displayText)
	colorText()
	updateStatusLine()
	if cfg.AutoScrollEnabled {
		textView.ScrollToEnd()
	}
}

// stopTTSIfNotForUser: character specific context, not meant fot the human to hear
func stopTTSIfNotForUser(msg *models.RoleMsg) {
	if strings.Contains(cfg.CurrentAPI, "/chat") || !cfg.CharSpecificContextEnabled {
		return
	}
	viewingAs := cfg.UserRole
	if cfg.WriteNextMsgAs != "" {
		viewingAs = cfg.WriteNextMsgAs
	}
	// stop tts if msg is not for user
	if !slices.Contains(msg.KnownTo, viewingAs) && cfg.TTS_ENABLED {
		signalTTSDone()
	}
}

func colorText() {
	textView.SetText(styleChatText(textView.GetText(false)))
}

// styleChatText applies the chat transcript's inline markup to already-rendered
// text: code and thinking blocks, quotes, emphasis, backticks, LaTeX and
// Markdown tables.
func styleChatText(text string) string {
	quoteReplacer := strings.NewReplacer(
		`”`, `"`,
		`“`, `"`,
		`“`, `"`,
		`”`, `"`,
		`**`, `*`,
	)
	text = quoteReplacer.Replace(text)
	// Step 1: Extract code blocks and replace them with unique placeholders
	var codeBlocks []string
	placeholder := "__CODE_BLOCK_%d__"
	counter := 0
	// thinking
	var thinkBlocks []string
	placeholderThink := "__THINK_BLOCK_%d__"
	counterThink := 0
	// Replace code blocks with placeholders and store their styled versions
	text = models.CodeBlockRE.ReplaceAllStringFunc(text, func(match string) string {
		// Style the code block and store it
		styled := fmt.Sprintf("[red::i]%s[-:-:-]", match)
		codeBlocks = append(codeBlocks, styled)
		// Generate a unique placeholder (e.g., "__CODE_BLOCK_0__")
		id := fmt.Sprintf(placeholder, counter)
		counter++
		return id
	})
	text = models.ThinkRE.ReplaceAllStringFunc(text, func(match string) string {
		// Style the think block and store it
		styled := fmt.Sprintf("[gray::i]%s[-:-:-]", match)
		thinkBlocks = append(thinkBlocks, styled)
		// Generate a unique placeholder (e.g., "__THINK_BLOCK_0__")
		id := fmt.Sprintf(placeholderThink, counterThink)
		counterThink++
		return id
	})
	// Headings before the inline passes: they own their whole line, so the
	// hashes go first rather than tripping the emphasis/quote regexes. Running
	// after the extraction above keeps the inside of code and thinking blocks
	// untouched. Lines already carrying a style tag (this function's own
	// output) are skipped inside, which makes the pass idempotent.
	text = renderMarkdownHeaders(text)
	// Step 2: Apply other regex styles to the non-code parts
	text = models.QuotesRE.ReplaceAllString(text, `[orange::-]$1[-:-:-]`)
	text = models.StarRE.ReplaceAllString(text, `[turquoise::i]$1[-:-:-]`)
	text = models.SingleBacktickRE.ReplaceAllString(text, "`[pink::i]$1[-:-:-]`")
	// text = tools.ThinkRE.ReplaceAllString(text, `[yellow::i]$1[-:-:-]`)
	// Step 3: Restore the styled code blocks from placeholders
	for i, cb := range codeBlocks {
		text = strings.Replace(text, fmt.Sprintf(placeholder, i), cb, 1)
	}
	for i, tb := range thinkBlocks {
		text = strings.Replace(text, fmt.Sprintf(placeholderThink, i), tb, 1)
	}
	// text = strings.ReplaceAll(text, `$\rightarrow$`, "->")
	text = RenderLatex(text)
	text = alignMarkdownTables(text)
	return text
}

func updateStatusLine() {
	if cfg.CLIMode {
		return // no status line in cli mode
	}
	if statusLineWidget == nil {
		return // TUI not initialized yet
	}
	status := makeStatusLine()
	statusLineWidget.SetText(status)
	// Height is updated from the main goroutine in BeforeDrawFunc, which also
	// catches terminal resizes (resizeStatusLine mutates the flex, so it must
	// not run from background update callers).
}

// statusLineHeightForWidth returns the number of terminal rows the status line
// needs at the given width, accounting for tview style tags and word wrapping.
func statusLineHeightForWidth(text string, width int) int {
	if width <= 0 {
		width = 80
	}
	lines := len(tview.WordWrap(text, width))
	if lines < 1 {
		return 1
	}
	return lines
}

// statusLineWidth returns the best known width for the main chat flex. The
// flex's own rect can still hold tview's 15x10 default before the first draw,
// so the terminal width captured at init / refreshed before each draw is used.
func statusLineWidth() int {
	if termCols > 0 {
		return termCols
	}
	return 80
}

// statusLineDesiredHeight computes how many rows the status widget needs.
func statusLineDesiredHeight() int {
	if statusLineWidget == nil {
		return 1
	}
	want := statusLineHeightForWidth(statusLineWidget.GetText(false), statusLineWidth())
	if flex != nil {
		if _, _, _, fh := flex.GetInnerRect(); fh > 4 && want > fh-4 {
			want = fh - 4 // never let the status line squeeze out the chat
		}
	}
	if want < 1 {
		want = 1
	}
	return want
}

// resizeStatusLine updates the status line's fixed height in flex. width and
// maxHeight are optional (zero = derive from the flex / current term size).
func resizeStatusLine(width, maxHeight int) {
	if flex == nil || statusLineWidget == nil {
		return
	}
	if width <= 0 {
		width = statusLineWidth()
	}
	want := statusLineHeightForWidth(statusLineWidget.GetText(false), width)
	if maxHeight <= 0 {
		if _, _, _, fh := flex.GetInnerRect(); fh > 0 {
			maxHeight = fh
		}
	}
	if maxHeight > 4 && want > maxHeight-4 {
		want = maxHeight - 4
	}
	if want < 1 {
		want = 1
	}
	flex.ResizeItem(statusLineWidget, want, 0)
}

// addStatusLineToFlex appends the status line with its current required height.
func addStatusLineToFlex() {
	if !positionVisible || flex == nil || statusLineWidget == nil {
		return
	}
	flex.AddItem(statusLineWidget, statusLineDesiredHeight(), 0, false)
}

func initSysCards() ([]*models.CharCard, error) {
	cards := []*models.CharCard{}
	// Always include the basic (default) assistant card
	assistantCard := &models.CharCard{
		ID:        basicCard.ID,
		SysPrompt: basicCard.SysPrompt,
		FirstMsg:  basicCard.FirstMsg,
		Role:      basicCard.Role,
		FilePath:  basicCard.FilePath,
	}
	cards = append(cards, assistantCard)
	fileCards, err := pngmeta.ReadDirCards(cfg.SysDir, cfg.UserRole, logger)
	if err != nil {
		logger.Error("failed to read sys dir", "error", err)
		return nil, err
	}
	for _, cc := range fileCards {
		if cc.Role == "" {
			logger.Warn("empty role", "file", cc.FilePath)
			continue
		}
		if cc.ID == "" {
			cc.ID = models.ComputeCardID(cc.Role, cc.FilePath)
		}
		sysMap[cc.ID] = cc
		roleToID[cc.Role] = cc.ID
		cards = append(cards, cc)
	}
	return cards, nil
}

func startNewChat(keepSysP bool) {
	id, err := store.ChatGetMaxID()
	if err != nil {
		logger.Error("failed to get chat id", "error", err)
	}
	if ok := charToStart(cfg.AssistantRole, keepSysP); !ok {
		logger.Warn("no such sys msg", "name", cfg.AssistantRole)
	}
	// set chat body
	chatBody.Messages = chatBody.Messages[:2]
	textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
	cardID := currentCardID
	if cardID == "" {
		cardID = roleToID[cfg.AssistantRole]
	}
	newChat := &models.Chat{
		ID:        id + 1,
		Name:      fmt.Sprintf("%d_%s", id+1, cfg.AssistantRole),
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		// chat is written to db when we get first llm response (or any)
		// actual chat history (messages) would be parsed then
		Msgs:  "",
		Agent: cardID,
		Cwd:   currentWorkDir(),
	}
	activeChatName = newChat.Name
	chatMap[newChat.Name] = newChat
	updateStatusLine()
	colorText()
}

func forkChat(forkIndex int) {
	id, err := store.ChatGetMaxID()
	if err != nil {
		logger.Error("failed to get chat id", "error", err)
	}
	var forked []models.RoleMsg
	if forkIndex < 2 {
		if len(chatBody.Messages) >= 2 {
			forked = append([]models.RoleMsg{}, chatBody.Messages[:2]...)
		}
	} else {
		forked = append([]models.RoleMsg{}, chatBody.Messages[:forkIndex+1]...)
	}
	chatBody.Messages = forked
	textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
	cardID := currentCardID
	if cardID == "" {
		cardID = roleToID[cfg.AssistantRole]
	}
	newChat := &models.Chat{
		ID:        id + 1,
		Name:      fmt.Sprintf("%d_%s", id+1, cfg.AssistantRole),
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Msgs:      "",
		Agent:     cardID,
		Cwd:       currentWorkDir(),
	}
	activeChatName = newChat.Name
	chatMap[newChat.Name] = newChat
	updateStatusLine()
	colorText()
}

func renameUser(oldname, newname string) {
	if oldname == "" {
		// not provided; deduce who user is
		// INFO: if user not yet spoke, it is hard to replace mentions in sysprompt and first message about thme
		roles := chatBody.ListRoles()
		for _, role := range roles {
			if role == cfg.AssistantRole {
				continue
			}
			if role == "tool" {
				continue
			}
			if role == "system" {
				continue
			}
			oldname = role
			break
		}
		if oldname == "" {
			// still
			logger.Warn("fn: renameUser; failed to find old name", "newname", newname)
			return
		}
	}
	viewText := textView.GetText(false)
	viewText = strings.ReplaceAll(viewText, oldname, newname)
	chatBody.Rename(oldname, newname)
	textView.SetText(viewText)
}

func setLogLevel(sl string) {
	switch sl {
	case "Debug":
		logLevel.Set(-4)
	case "Info":
		logLevel.Set(0)
	case "Warn":
		logLevel.Set(4)
	}
}

func listRolesWithUser() []string {
	roles := listChatRoles()
	// Remove user role if it exists in the list (to avoid duplicates and ensure it's at position 0)
	filteredRoles := make([]string, 0, len(roles))
	for _, role := range roles {
		if role != cfg.UserRole {
			filteredRoles = append(filteredRoles, role)
		}
	}
	// Prepend user role to the beginning of the list
	result := append([]string{cfg.UserRole}, filteredRoles...)
	slices.Sort(result)
	return result
}

func loadImage() error {
	filepath := defaultImage
	cc := GetCardByRole(cfg.AssistantRole)
	if cc != nil {
		if strings.HasSuffix(cc.FilePath, ".png") {
			filepath = cc.FilePath
		}
	}
	file, err := os.Open(filepath)
	if err != nil {
		return fmt.Errorf("failed to open image: %w", err)
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	if err != nil {
		return fmt.Errorf("failed to decode image: %w", err)
	}
	imgView.SetImage(img)
	return nil
}

func strInSlice(s string, sl []string) bool {
	for _, el := range sl {
		if strings.EqualFold(s, el) {
			return true
		}
	}
	return false
}

// isOpenCodeGoAPI reports whether api points at an OpenCode Go endpoint
// (https://opencode.ai/docs/go). It matches both the OpenAI-compatible
// inference path and the zen path, plus any custom endpoint configured via
// OpenCodeGoChatAPI.
func isOpenCodeGoAPI(api string) bool {
	if api == "" {
		return false
	}
	if strings.Contains(api, "opencode.ai/inference/go") ||
		strings.Contains(api, "opencode.ai/zen/go") {
		return true
	}
	return cfg != nil && cfg.OpenCodeGoChatAPI != "" && api == cfg.OpenCodeGoChatAPI
}

// isLocalLlamacpp checks if the current API is a local llama.cpp instance.
func isLocalLlamacpp() bool {
	if isOpenCodeGoAPI(cfg.CurrentAPI) {
		return false
	}
	if strings.Contains(cfg.CurrentAPI, "openrouter") || strings.Contains(cfg.CurrentAPI, "deepseek") {
		return false
	}
	return true
}

// getModelColor returns the cached color tag for the model name.
// The cached value is updated by a background goroutine every 5 seconds.
// For non-local models, returns orange. For local llama.cpp models, returns green if loaded, red if not.
func getModelColor() string {
	return cachedModelColor.Load().(string)
}

func makeStatusLine() string {
	isRecording := false
	if asr != nil {
		isRecording = asr.IsRecording()
	}
	persona := cfg.UserRole
	if cfg.WriteNextMsgAs != "" {
		persona = cfg.WriteNextMsgAs
	}
	botPersona := cfg.AssistantRole
	if cfg.WriteNextMsgAsCompletionAgent != "" {
		botPersona = cfg.WriteNextMsgAsCompletionAgent
	}
	// Add image attachment info to status line
	var imageInfo string
	if len(pendingImageAttachments) > 0 {
		if len(pendingImageAttachments) == 1 {
			imageName := path.Base(pendingImageAttachments[0])
			imageInfo = fmt.Sprintf(" | attached img: [orange:-:b]%s[-:-:-]", imageName)
		} else {
			names := make([]string, len(pendingImageAttachments))
			for i, p := range pendingImageAttachments {
				names[i] = path.Base(p)
			}
			last := names[len(names)-1]
			count := len(names) - 1
			if count == 1 {
				imageInfo = fmt.Sprintf(" | attached imgs: [orange:-:b]%s[-:-:-] +1 more", last)
			} else {
				imageInfo = fmt.Sprintf(" | attached imgs: [orange:-:b]%s[-:-:-] +%d more", last, count)
			}
		}
	} else {
		imageInfo = ""
	}
	// Add shell mode status to status line
	var shellModeInfo string
	if shellMode {
		shellModeInfo = " | [green:-:b]SHELL MODE[-:-:-]"
	}
	if shellRunning.Load() {
		shellModeInfo += " | [yellow:-:b]shell command running[-:-:-] (ctrl+c to cancel)"
	}
	// Get model color based on load status for local llama.cpp models
	modelColor := getModelColor()
	// Chat-completions endpoints always send custom personas as plain
	// user/assistant roles, so completion-only controls are hidden there.
	isCompletionAPI := !strings.Contains(cfg.CurrentAPI, "chat")
	skipLLMResp := ""
	completionRoles := ""
	if isCompletionAPI {
		skipLLMResp = fmt.Sprintf(" | [%s:-:b]skip LLM resp[-:-:-] (F10)", boolColors[cfg.SkipLLMResp])
		completionRoles = fmt.Sprintf(statusLineCompletionTempl, persona, botPersona)
	}
	statusLine := fmt.Sprintf(statusLineTempl, activeChatName,
		boolColors[cfg.ToolUse], modelColor, chatBody.Model, skipLLMResp,
		cfg.CurrentAPI) + completionRoles
	if cfg.STT_ENABLED {
		recordingS := fmt.Sprintf(" | [%s:-:b]voice recording[-:-:-] (ctrl+r)",
			boolColors[isRecording])
		statusLine += recordingS
	}
	if liveMode.Load() {
		statusLine += " | [green:-:b]LIVE[-:-:-] (F11)"
	}
	if cfg.TTS_ENABLED {
		statusLine += fmt.Sprintf(" | tts: [orange:-:b]%s[-:-:-] (ctrl+p)", activeTTSPresetName())
	}
	// completion endpoint
	if isCompletionAPI {
		roleInject := fmt.Sprintf(" | [%s:-:b]role injection[-:-:-] (alt+7)", boolColors[injectRole])
		statusLine += roleInject
	}
	// context tokens
	contextTokens := getContextTokens()
	maxCtx := getMaxContextTokens()
	if maxCtx == 0 {
		maxCtx = 16384
	}
	if contextTokens > 0 {
		contextInfo := fmt.Sprintf(" | context-estim: [orange:-:b]%d/%d[-:-:-]", contextTokens, maxCtx)
		statusLine += contextInfo
	}
	// // helpful in debug of img view, not needed in use
	// row, _ := textView.GetScrollOffset()
	// scrollInfo := fmt.Sprintf(" | [green:-:b]row=%d[-:-:-]", row)
	// if first, last, atTop, atBottom, ok := getVisibleMsgRange(); ok {
	// 	var label string
	// 	if first == last {
	// 		label = fmt.Sprintf("msg=%d", first)
	// 	} else {
	// 		label = fmt.Sprintf("msgs=%d-%d", first, last)
	// 	}
	// 	switch {
	// 	case atTop && atBottom:
	// 		label += " ALL"
	// 	case atTop:
	// 		label += " TOP"
	// 	case atBottom:
	// 		label += " END"
	// 	}
	// 	scrollInfo += fmt.Sprintf(" [green:-:b]%s[-:-:-]", label)
	// }
	// statusLine += scrollInfo
	return statusLine + imageInfo + shellModeInfo
}

// msgLineRange tracks which rendered line range a message occupies.
type msgLineRange struct {
	msgIdx    int
	role      string
	lineStart int
	lineEnd   int
}

// msgHeader is what a transcript line's "(idx) <role>:" prefix says about the
// message it starts.
type msgHeader struct {
	idx  int
	role string
}

// parseMsgHeader extracts the index and role from a line if it starts with a
// message header like "(0) <role>:". Message bodies that happen to contain such
// a line are indistinguishable from real headers here, as in the whole
// transcript parser.
func parseMsgHeader(line string) (msgHeader, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "(") {
		return msgHeader{}, false
	}
	closeParen := strings.IndexByte(line, ')')
	if closeParen < 0 {
		return msgHeader{}, false
	}
	idx, err := strconv.Atoi(line[1:closeParen])
	if err != nil {
		return msgHeader{}, false
	}
	rest := strings.TrimSpace(line[closeParen+1:])
	if !strings.HasPrefix(rest, "<") {
		return msgHeader{}, false
	}
	gtEnd := strings.IndexByte(rest, '>')
	if gtEnd < 0 {
		return msgHeader{}, false
	}
	if strings.TrimSpace(rest[gtEnd+1:]) != ":" {
		return msgHeader{}, false
	}
	return msgHeader{idx: idx, role: strings.TrimSpace(rest[1:gtEnd])}, true
}

// countRenderedLinesOfLine returns how many rendered (wrapped) lines a
// single logical line occupies at the given terminal width.
func countRenderedLinesOfLine(line string, width int) int {
	if width <= 0 {
		width = 80
	}
	lineWidth := tview.TaggedStringWidth(line)
	if lineWidth <= 0 {
		return 1
	}
	rendered := (lineWidth + width - 1) / width
	return max(rendered, 1)
}

// transcriptMsgSpans returns the rendered-line span of every message in the
// transcript, in display order, together with the total number of rendered
// lines. width is the text view's inner width, needed to account for soft
// wrapping. The spans are what scrolling can target: a span's lineStart is the
// row its header lands on.
func transcriptMsgSpans(text string, width int) (spans []msgLineRange, totalLines int) {
	if text == "" {
		return nil, 0
	}
	var (
		cursor    int
		cur       msgHeader
		haveCur   bool
		spanStart int
	)
	for _, line := range strings.Split(text, "\n") {
		if h, ok := parseMsgHeader(line); ok {
			if haveCur {
				spans = append(spans, msgLineRange{
					msgIdx:    cur.idx,
					role:      cur.role,
					lineStart: spanStart,
					lineEnd:   cursor,
				})
			}
			cur, haveCur = h, true
			spanStart = cursor
		}
		cursor += countRenderedLinesOfLine(line, width)
	}
	if haveCur {
		spans = append(spans, msgLineRange{
			msgIdx:    cur.idx,
			role:      cur.role,
			lineStart: spanStart,
			lineEnd:   cursor,
		})
	}
	return spans, cursor
}

// jumpToUserMsg scrolls the chat view to the next (dir > 0) or the previous
// (dir < 0) message written by the user, relative to the top of what is on
// screen. It returns the message index it landed on, or -1 when there is no
// such message, which is also what happens at either end of the transcript.
//
// Only cfg.UserRole counts as a user message: a turn the human wrote while
// "writing as" another character is indistinguishable from that character's own
// turns in the transcript, so it is not a stop.
func jumpToUserMsg(dir int) int {
	if textView == nil || cfg == nil || cfg.UserRole == "" {
		return -1
	}
	userRole := cfg.UserRole
	_, _, width, height := textView.GetInnerRect()
	spans, totalLines := transcriptMsgSpans(textView.GetText(true), width)
	if len(spans) == 0 {
		return -1
	}
	if height < 0 {
		height = 0
	}
	// Rows a span can actually be scrolled to: everything shorter than the
	// viewport-end clamps to the bottom, so two spans down there are
	// indistinguishable and j must not keep stopping on the same one.
	maxScroll := max(totalLines-height, 0)
	reachable := func(s msgLineRange) int { return min(s.lineStart, maxScroll) }
	row, _ := textView.GetScrollOffset()
	target := -1
	if dir > 0 {
		for i, s := range spans {
			if s.role == userRole && reachable(s) > row {
				target = i
				break
			}
		}
	} else {
		for i := len(spans) - 1; i >= 0; i-- {
			if spans[i].role == userRole && reachable(spans[i]) < row {
				target = i
				break
			}
		}
	}
	if target < 0 {
		return -1
	}
	textView.ScrollTo(reachable(spans[target]), 0)
	return spans[target].msgIdx
}

// getVisibleMsgRange returns the range of message indices currently visible
// in the textView widget, plus whether the view is at the top or bottom
// of the text. Returns ok=false if no messages are visible or the chat
// is empty.
func getVisibleMsgRange() (first, last int, atTop, atBottom bool, ok bool) {
	row, _ := textView.GetScrollOffset()
	_, _, width, height := textView.GetInnerRect()
	if width <= 0 || height <= 0 {
		return 0, 0, false, false, false
	}
	lastVisible := row + height - 1
	msgSpans, cursor := transcriptMsgSpans(textView.GetText(true), width)
	if len(msgSpans) == 0 {
		return 0, 0, false, false, false
	}
	first = -1
	last = -1
	for _, s := range msgSpans {
		if s.lineStart <= lastVisible && s.lineEnd > row {
			if first == -1 || s.msgIdx < first {
				first = s.msgIdx
			}
			if s.msgIdx > last {
				last = s.msgIdx
			}
		}
	}
	if first < 0 {
		return 0, 0, false, false, false
	}
	atTop = row == 0
	atBottom = row+height >= cursor
	return first, last, atTop, atBottom, true
}

// findFirstImageInMsg returns the file path of the first valid image in the
// given message, or empty string if none found.
func findFirstImageInMsg(msgIdx int) string {
	if msgIdx < 0 || msgIdx >= len(chatBody.Messages) {
		return ""
	}
	msg := &chatBody.Messages[msgIdx]
	if !msg.HasContentParts {
		return ""
	}
	for _, part := range msg.ContentParts {
		var displayPath string
		switch p := part.(type) {
		case models.ImageContentPart:
			displayPath = p.Path
		case map[string]any:
			if partType, exists := p["type"]; exists && partType == "image_url" {
				if pathVal, pathExists := p["path"]; pathExists {
					if pathStr, isStr := pathVal.(string); isStr {
						displayPath = pathStr
					}
				}
			}
		}
		if displayPath != "" && tools.IsImageFile(displayPath) {
			if _, err := os.Stat(displayPath); err == nil {
				return displayPath
			}
		}
	}
	return ""
}

// destroyChatOverlay destroys the current ueberzug image overlay if any.
func destroyChatOverlay() {
	if currentChatOverlayImg != nil {
		currentChatOverlayImg.Destroy()
		currentChatOverlayImg = nil
	}
}

// displayImageOverlay decodes, resizes, and shows an image overlay at the
// top-right corner of the terminal using ueberzug.
func displayImageOverlay(imgPath string) {
	file, err := os.Open(imgPath)
	if err != nil {
		destroyChatOverlay()
		return
	}
	defer file.Close()
	imgData, _, err := image.Decode(file)
	if err != nil {
		destroyChatOverlay()
		return
	}
	const maxSize = 500
	scaledImg := resize.Resize(0, uint(maxSize), imgData, resize.Lanczos3)
	geom, err := getTerminalGeometry()
	if err != nil {
		destroyChatOverlay()
		return
	}
	bounds := scaledImg.Bounds()
	cellH := geom.Height / geom.Rows
	padding := cellH
	pixelX := geom.X + geom.Width - bounds.Dx() - padding
	pixelY := geom.Y + padding
	destroyChatOverlay()
	uimg, err := ueberzug.NewImage(scaledImg, pixelX, pixelY)
	if err != nil {
		return
	}
	currentChatOverlayImg = uimg
}

// updateImageOverlay checks the currently visible message range and shows an
// image overlay for the best candidate (middle-most visible message with an
// image). It skips if nothing changed since the last call.
func updateImageOverlay() {
	if !ueberzugAvailable || !cfg.ImagePreview {
		destroyChatOverlay()
		return
	}
	if name, _ := pages.GetFrontPage(); name != "main" {
		destroyChatOverlay()
		return
	}
	currentRow, _ := textView.GetScrollOffset()
	if currentRow == overlayLastRow {
		return
	}
	first, last, _, _, ok := getVisibleMsgRange()
	if !ok {
		destroyChatOverlay()
		overlayLastRow = currentRow
		overlayLastMsgIdx = -1
		return
	}
	if overlayLastMsgIdx >= first && overlayLastMsgIdx <= last {
		overlayLastRow = currentRow
		return
	}
	midMsg := (first + last) / 2
	bestIdx := -1
	bestPath := ""
	for offset := 0; offset <= max(midMsg-first, last-midMsg); offset++ {
		for _, tryIdx := range []int{midMsg + offset, midMsg - offset} {
			if tryIdx < first || tryIdx > last {
				continue
			}
			if path := findFirstImageInMsg(tryIdx); path != "" {
				if bestIdx == -1 {
					bestIdx = tryIdx
					bestPath = path
				}
				if tryIdx == midMsg {
					goto found
				}
			}
		}
	}
	// Fall back to last visible message
	if bestIdx == -1 {
		if path := findFirstImageInMsg(last); path != "" {
			bestIdx = last
			bestPath = path
		}
	}
found:
	if bestIdx < 0 || bestPath == "" {
		destroyChatOverlay()
		overlayLastRow = currentRow
		overlayLastMsgIdx = -1
		return
	}
	displayImageOverlay(bestPath)
	overlayLastRow = currentRow
	overlayLastMsgIdx = bestIdx
}

// fetchSlotTokens queries the llama.cpp /slots endpoint to get the actual
// prompt token count for the current model. Runs in a goroutine to avoid
// blocking the TUI. Results are stored in cachedSlotTokens.
func fetchSlotTokens() {
	if !isLocalLlamacpp() {
		return
	}
	cachedSlotTokens = 0
	currentModel := chatBody.Model
	currentAPI := cfg.CurrentAPI
	go func() {
		u, err := url.Parse(currentAPI)
		if err != nil {
			return
		}
		slotsURL := u.Scheme + "://" + u.Host + "/slots?model=" + currentModel
		req, err := http.NewRequest("GET", slotsURL, nil)
		if err != nil {
			logger.Warn("failed to create slots request", "error", err)
			return
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			logger.Warn("failed to fetch slots", "error", err, "url", slotsURL)
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			logger.Warn("failed to read slots response", "error", err)
			return
		}
		var slots []struct {
			NPromptTokens int `json:"n_prompt_tokens"`
		}
		if err := json.Unmarshal(body, &slots); err != nil {
			logger.Warn("failed to parse slots response", "error", err)
			return
		}
		if len(slots) > 0 {
			cachedSlotTokens = slots[0].NPromptTokens
			logger.Debug("fetched slot tokens", "tokens", cachedSlotTokens, "model", currentModel)
			// app is nil in CLI/mission modes; QueueUpdateDraw would panic there
			if app == nil {
				return
			}
			app.QueueUpdateDraw(func() {
				updateStatusLine()
			})
		}
	}()
}

func getContextTokens() int {
	if cachedSlotTokens > 0 {
		return cachedSlotTokens
	}
	if chatBody == nil || chatBody.Messages == nil {
		return 0
	}
	return estimateMessagesTokens(chatBody.Messages)
}

const deepseekContext = 128000

// openCodeGoContext is the context window used for OpenCode Go models, whose
// /models endpoint only lists IDs without context metadata.
const openCodeGoContext = 1_000_000

func getMaxContextTokens() int {
	if chatBody == nil || chatBody.Model == "" {
		return 0
	}
	modelName := chatBody.Model
	switch {
	case isOpenCodeGoAPI(cfg.CurrentAPI):
		return openCodeGoContext
	case strings.Contains(cfg.CurrentAPI, "openrouter"):
		if orModelsData != nil {
			for i := range orModelsData.Data {
				m := &orModelsData.Data[i]
				if m.ID == modelName {
					return m.ContextLength
				}
			}
		}
	case strings.Contains(cfg.CurrentAPI, "deepseek"):
		return deepseekContext
	default:
		if localModelsData != nil {
			for i := range localModelsData.Data {
				m := &localModelsData.Data[i]
				if m.ID == modelName {
					for _, arg := range m.Status.Args {
						if strings.HasPrefix(arg, "--ctx-size") {
							if strings.Contains(arg, "=") {
								val := strings.Split(arg, "=")[1]
								if n, err := strconv.Atoi(val); err == nil {
									return n
								}
							} else {
								idx := -1
								for j, a := range m.Status.Args {
									if a == "--ctx-size" && j+1 < len(m.Status.Args) {
										idx = j + 1
										break
									}
								}
								if idx != -1 {
									if n, err := strconv.Atoi(m.Status.Args[idx]); err == nil {
										return n
									}
								}
							}
						}
					}
				}
			}
		}
	}
	return 0
}

// set of roles within card definition and mention in chat history
func listChatRoles() []string {
	currentChat, ok := chatMap[activeChatName]
	cbc := chatBody.ListRoles()
	if !ok {
		return cbc
	}
	currentCard, ok := sysMap[currentChat.Agent]
	if !ok {
		logger.Warn("failed to find current card", "agent", currentChat.Agent)
		return cbc
	}
	charset := []string{}
	for _, name := range currentCard.Characters {
		if !strInSlice(name, cbc) {
			charset = append(charset, name)
		}
	}
	charset = append(charset, cbc...)
	return charset
}

func deepseekModelValidator() error {
	if cfg.CurrentAPI == cfg.DeepSeekChatAPI || cfg.CurrentAPI == cfg.DeepSeekCompletionAPI {
		if chatBody.Model != "deepseek-chat" && chatBody.Model != "deepseek-reasoner" {
			showToast("bad request", "wrong deepseek model name")
			return nil
		}
	}
	return nil
}

// == shellmode ==

// State of the shell command currently running in the background. Only one
// runs at a time: the prompt stays usable for scrolling and typing, but a
// second submission is rejected rather than interleaving two transcripts.
var (
	shellRunning  atomic.Bool
	shellCancelMu sync.Mutex
	shellCancel   context.CancelFunc
)

func toggleShellMode() {
	shellMode = !shellMode
	setShellMode(shellMode)
	if shellMode {
		shellInput.SetLabel(fmt.Sprintf("[%s]$ ", shellDir))
	} else {
		textArea.SetPlaceholder("input is multiline; press <Enter> to start the next line;\npress <Esc> to send the message.")
	}
	updateStatusLine()
}

func updateFlexLayout() {
	if fullscreenMode {
		// flex already contains only focused widget; do nothing
		return
	}
	destroyChatOverlay()
	flex.Clear()
	flex.AddItem(textView, 0, 40, false)
	addLiveViewToFlex()
	if shellMode {
		// Single-line input, no border: 3 rows of padding is plenty.
		flex.AddItem(shellInput, 3, 0, false)
	} else {
		// Use bottomFlexSize, not a fixed proportion: the text area is
		// auto-sized by resizeTextArea (multiline input), and re-adding it
		// with a proportional size here discarded that sizing on every
		// layout rebuild (Alt+1 shell toggle, Alt+6, fullscreen exit).
		// Note resizeTextArea cannot repair it afterwards, because it
		// early-returns when the size already matches - only the flex itself
		// was wrong.
		flex.AddItem(bottomFlex, bottomFlexSize, 0, true)
	}
	addStatusLineToFlex()
	// Keep focus on currently focused widget
	focused := app.GetFocus()
	switch {
	case focused == textView:
		app.SetFocus(textView)
	case shellMode:
		app.SetFocus(shellInput)
	default:
		app.SetFocus(textArea)
	}
}

// shellOutput is the combined stdout/stderr sink for a running shell command.
// os/exec copies the two streams from separate goroutines, so writes are
// locked; the transcript pump drains pending text on a timer rather than per
// write so a chatty command cannot flood the tview update queue.
type shellOutput struct {
	mu      sync.Mutex
	pending strings.Builder
	total   int
	last    byte
}

func (o *shellOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	o.pending.Write(p)
	o.total += len(p)
	if len(p) > 0 {
		o.last = p[len(p)-1]
	}
	o.mu.Unlock()
	return len(p), nil
}

func (o *shellOutput) take() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.pending.String()
	o.pending.Reset()
	return s
}

func (o *shellOutput) hasOutput() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.total > 0
}

func (o *shellOutput) endsWithNewline() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.total == 0 || o.last == '\n'
}

// queueUIUpdate serializes a UI mutation onto the tview event loop. Shell
// commands run in a goroutine; touching widgets from there would race with
// tview's main loop.
func queueUIUpdate(fn func()) {
	if app == nil {
		fn()
		return
	}
	app.QueueUpdateDraw(fn)
}

// appendShellChunk writes streamed output to the transcript and the reserved
// chat message. Must run on the event loop (or with no app in tests).
func appendShellChunk(chunk string, msgIdx int) {
	if chunk == "" {
		return
	}
	fmt.Fprint(textView, chunk)
	if msgIdx >= 0 && msgIdx < len(chatBody.Messages) {
		chatBody.Messages[msgIdx].Content += chunk
	}
	if cfg.AutoScrollEnabled {
		textView.ScrollToEnd()
	}
}

// cancelShellCommand stops the currently running shell command, if any. The
// whole process group is killed so children (e.g. make -> python) do not keep
// running after the shell exits.
func cancelShellCommand() bool {
	if !shellRunning.Load() {
		return false
	}
	shellCancelMu.Lock()
	cancel := shellCancel
	shellCancelMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// executeCommandAndDisplay submits a shell-mode command. It returns true when
// the input should be cleared (accepted, or the cd fast path ran); false when
// rejected because another command is still running.
//
// Long commands must not run on the tview event goroutine: CombinedOutput
// there froze redraws and key handling until the process exited. The command
// now runs in the background, its output is streamed into the transcript, and
// the status line shows that it is running (Ctrl+C / F6 cancels it).
func executeCommandAndDisplay(cmdText string) bool {
	cmdText = strings.TrimSpace(cmdText)
	if cmdText == "" {
		fmt.Fprintf(textView, "\n[red]Error: No command provided[-:-:-]\n")
		if cfg.AutoScrollEnabled {
			textView.ScrollToEnd()
		}
		colorText()
		return true
	}
	if shellRunning.Load() {
		showToast("shell", "a command is still running (ctrl+c to cancel)")
		return false
	}
	workingDir := shellDir
	if workingDir == "" {
		workingDir = cfg.FilePickerDir
	}
	// Handle cd specially: the shell tracks its own cwd, which starts at the
	// directory gf-lt was launched from and is independent of FilePickerDir
	// (the file picker / agent workspace root).
	if cmdText == "cd" || strings.HasPrefix(cmdText, "cd ") {
		newDir := strings.TrimSpace(strings.TrimPrefix(cmdText, "cd"))
		if newDir == "" || newDir == "~" {
			newDir = os.Getenv("HOME")
		} else if strings.HasPrefix(newDir, "~/") {
			newDir = filepath.Join(os.Getenv("HOME"), newDir[2:])
		}
		// Resolve relative paths against the shell's cwd, like a real shell.
		if !filepath.IsAbs(newDir) {
			newDir = filepath.Join(workingDir, newDir)
		}
		newDir = filepath.Clean(newDir)
		// Check if directory exists
		if info, err := os.Stat(newDir); err == nil && info.IsDir() {
			shellDir = newDir
			workingDir = newDir
			// Update shell input label with new directory
			shellInput.SetLabel(fmt.Sprintf("[%s]$ ", shellDir))
			outputContent := workingDir
			// Add the command being executed to the chat
			fmt.Fprintf(textView, "\n[-:-:b](%d) <%s>: [-:-:-]\n$ %s\n",
				len(chatBody.Messages), cfg.ToolRole, cmdText)
			fmt.Fprintf(textView, "%s\n", outputContent)
			combinedMsg := models.RoleMsg{
				Role:    cfg.ToolRole,
				Content: "$ " + cmdText + "\n\n" + outputContent,
			}
			chatBody.Messages = append(chatBody.Messages, combinedMsg)
			if cfg.AutoScrollEnabled {
				textView.ScrollToEnd()
			}
			colorText()
			return true
		} else {
			outputContent := "cd: " + newDir + ": No such file or directory"
			fmt.Fprintf(textView, "\n[-:-:b](%d) <%s>: [-:-:-]\n$ %s\n",
				len(chatBody.Messages), cfg.ToolRole, cmdText)
			fmt.Fprintf(textView, "[red]%s[-:-:-]\n", outputContent)
			combinedMsg := models.RoleMsg{
				Role:    cfg.ToolRole,
				Content: "$ " + cmdText + "\n\n" + outputContent,
			}
			chatBody.Messages = append(chatBody.Messages, combinedMsg)
			if cfg.AutoScrollEnabled {
				textView.ScrollToEnd()
			}
			colorText()
			return true
		}
	}

	runCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", cmdText)
	cmd.Dir = workingDir
	// Own process group so cancel stops children (make -> python), not just
	// the /bin/sh wrapper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second

	out := &shellOutput{}
	cmd.Stdout = out
	cmd.Stderr = out

	shellCancelMu.Lock()
	shellCancel = cancel
	shellCancelMu.Unlock()
	shellRunning.Store(true)

	// Echo the command and reserve its message slot immediately, so a slow
	// command is visibly running instead of looking like a frozen UI.
	msgIdx := len(chatBody.Messages)
	fmt.Fprintf(textView, "\n[-:-:b](%d) <%s>: [-:-:-]\n$ %s\n", msgIdx, cfg.ToolRole, cmdText)
	chatBody.Messages = append(chatBody.Messages, models.RoleMsg{
		Role:    cfg.ToolRole,
		Content: "$ " + cmdText + "\n\n",
	})
	if cfg.AutoScrollEnabled {
		textView.ScrollToEnd()
	}
	updateStatusLine()

	// Record it now: a long or cancelled command should still be recallable.
	if len(shellHistory) == 0 || shellHistory[len(shellHistory)-1] != cmdText {
		shellHistory = append(shellHistory, cmdText)
	}
	shellHistoryPos = -1

	go func() {
		defer cancel()
		var runErr error
		if err := cmd.Start(); err != nil {
			runErr = err
		} else {
			stopPump := make(chan struct{})
			pumpDone := make(chan struct{})
			go func() {
				defer close(pumpDone)
				ticker := time.NewTicker(80 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-stopPump:
						return
					case <-ticker.C:
						if chunk := out.take(); chunk != "" {
							queueUIUpdate(func() { appendShellChunk(chunk, msgIdx) })
						}
					}
				}
			}()
			runErr = cmd.Wait()
			close(stopPump)
			<-pumpDone
		}
		cancelled := runCtx.Err() == context.Canceled
		queueUIUpdate(func() {
			if chunk := out.take(); chunk != "" {
				appendShellChunk(chunk, msgIdx)
			}
			statusView, statusContent := "", ""
			switch {
			case cancelled:
				statusView = "\n[yellow]^C cancelled[-:-:-]\n"
				statusContent = "\n^C cancelled\n"
			case runErr != nil:
				statusView = fmt.Sprintf("\n[red]Error: %s[-:-:-]\n", runErr.Error())
				statusContent = "\nError: " + runErr.Error() + "\n"
			case !out.hasOutput():
				statusView = "[green]Command executed successfully (no output)[-:-:-]\n"
				statusContent = "Command executed successfully (no output)"
			case !out.endsWithNewline():
				statusView = "\n"
				statusContent = "\n"
			}
			if statusView != "" {
				fmt.Fprint(textView, statusView)
				if msgIdx >= 0 && msgIdx < len(chatBody.Messages) {
					chatBody.Messages[msgIdx].Content += statusContent
				}
			}
			shellRunning.Store(false)
			shellCancelMu.Lock()
			shellCancel = nil
			shellCancelMu.Unlock()
			if cfg.AutoScrollEnabled {
				textView.ScrollToEnd()
			}
			colorText()
			updateStatusLine()
		})
	}()
	return true
}

// == search ==

// Global variables for search state
var searchResults []int
var searchResultLengths []int // To store the length of each match in the formatted string
var searchIndex int
var searchText string
var originalTextForSearch string

// performSearch searches for the given term in the textView content and highlights matches
func performSearch(term string) {
	searchText = term
	if searchText == "" {
		searchResults = nil
		searchResultLengths = nil
		originalTextForSearch = ""
		// Re-render text without highlights
		textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
		colorText()
		return
	}
	// Get formatted text and search directly in it to avoid mapping issues
	formattedText := textView.GetText(true)
	originalTextForSearch = formattedText
	searchTermLower := strings.ToLower(searchText)
	formattedTextLower := strings.ToLower(formattedText)
	// Find all occurrences of the search term in the formatted text directly
	formattedSearchResults := []int{}
	searchStart := 0
	for {
		pos := strings.Index(formattedTextLower[searchStart:], searchTermLower)
		if pos == -1 {
			break
		}
		absolutePos := searchStart + pos
		formattedSearchResults = append(formattedSearchResults, absolutePos)
		searchStart = absolutePos + len(searchText)
	}
	if len(formattedSearchResults) == 0 {
		// No matches found
		searchResults = nil
		searchResultLengths = nil
		notification := "Pattern not found: " + term
		showToast("search", notification)
		return
	}
	// Store the formatted text positions and lengths for accurate highlighting
	searchResults = formattedSearchResults
	// Create lengths array - all matches have the same length as the search term
	searchResultLengths = make([]int, len(formattedSearchResults))
	for i := range searchResultLengths {
		searchResultLengths[i] = len(searchText)
	}
	searchIndex = 0
	highlightCurrentMatch()
}

// highlightCurrentMatch highlights the current search match and scrolls to it
func highlightCurrentMatch() {
	if len(searchResults) == 0 || searchIndex >= len(searchResults) {
		return
	}
	// Get the stored formatted text
	formattedText := originalTextForSearch
	// For tview to properly support highlighting and scrolling, we need to work with its region system
	// Instead of just applying highlights, we need to add region tags to the text
	highlightedText := addRegionTags(formattedText, searchResults, searchResultLengths, searchIndex, searchText)
	// Update the text view with the text that includes region tags
	textView.SetText(highlightedText)
	// Highlight the current region and scroll to it
	// Need to identify which position in the results array corresponds to the current match
	// The region ID will be search_<position>_<index>
	currentRegion := fmt.Sprintf("search_%d_%d", searchResults[searchIndex], searchIndex)
	textView.Highlight(currentRegion).ScrollToHighlight()
	// Send notification about which match we're at
	notification := fmt.Sprintf("Match %d of %d", searchIndex+1, len(searchResults))
	showToast("search", notification)
}

// showSearchBar shows the search input field as an overlay
func showSearchBar() {
	// Create a temporary flex to combine search and main content
	updatedFlex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(searchField, 3, 0, true). // Search field at top
		AddItem(flex, 0, 1, false)        // Main flex layout below
	// Add the search overlay as a page
	pages.AddPage(searchPageName, updatedFlex, true, true)
	app.SetFocus(searchField)
}

// hideSearchBar hides the search input field
func hideSearchBar() {
	pages.RemovePage(searchPageName)
	// Return focus to the text view
	app.SetFocus(textView)
	// Clear the search field
	searchField.SetText("")
}

// Global variables for index overlay functionality
var indexPageName = "indexOverlay"

// showIndexBar shows the index input field as an overlay at the top
func showIndexBar() {
	// Create a temporary flex to combine index input and main content
	updatedFlex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(indexPickWindow, 3, 0, true). // Index field at top
		AddItem(flex, 0, 1, false)            // Main flex layout below
	// Add the index overlay as a page
	pages.AddPage(indexPageName, updatedFlex, true, true)
	app.SetFocus(indexPickWindow)
}

// hideIndexBar hides the index input field
func hideIndexBar() {
	pages.RemovePage(indexPageName)
	// Return focus to the text view
	app.SetFocus(textView)
	// Clear the index field
	indexPickWindow.SetText("")
}

func showForkBar() {
	updatedFlex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(forkPickWindow, 3, 0, true).
		AddItem(flex, 0, 1, false)
	pages.AddPage(forkPageName, updatedFlex, true, true)
	app.SetFocus(forkPickWindow)
}

func hideForkBar() {
	pages.RemovePage(forkPageName)
	app.SetFocus(textView)
	forkPickWindow.SetText("")
}

// addRegionTags adds region tags to search matches in the text for tview highlighting
func addRegionTags(text string, positions []int, lengths []int, currentIdx int, searchTerm string) string {
	if len(positions) == 0 {
		return text
	}
	var result strings.Builder
	lastEnd := 0
	for i, pos := range positions {
		endPos := pos + lengths[i]
		// Add text before this match
		if pos > lastEnd {
			result.WriteString(text[lastEnd:pos])
		}
		// The matched text, which may contain its own formatting tags
		actualText := text[pos:endPos]
		// Add region tag and highlighting for this match
		// Use a unique region id that includes the match index to avoid conflicts
		regionId := fmt.Sprintf("search_%d_%d", pos, i) // position + index to ensure uniqueness
		var highlightStart, highlightEnd string
		if i == currentIdx {
			// Current match - use different highlighting
			highlightStart = fmt.Sprintf(`["%s"][yellow:blue:b]`, regionId) // Current match with region and special highlight
			highlightEnd = `[-:-:-][""]`                                    // Reset formatting and close region
		} else {
			// Other matches - use regular highlighting
			highlightStart = fmt.Sprintf(`["%s"][gold:red:u]`, regionId) // Other matches with region and highlight
			highlightEnd = `[-:-:-][""]`                                 // Reset formatting and close region
		}
		result.WriteString(highlightStart)
		result.WriteString(actualText)
		result.WriteString(highlightEnd)
		lastEnd = endPos
	}
	// Add the rest of the text after the last processed match
	if lastEnd < len(text) {
		result.WriteString(text[lastEnd:])
	}
	return result.String()
}

// searchNext finds the next occurrence of the search term
func searchNext() {
	if len(searchResults) == 0 {
		showToast("search", "No search results to navigate")
		return
	}
	searchIndex = (searchIndex + 1) % len(searchResults)
	highlightCurrentMatch()
}

// searchPrev finds the previous occurrence of the search term
func searchPrev() {
	if len(searchResults) == 0 {
		showToast("search", "No search results to navigate")
		return
	}
	if searchIndex == 0 {
		searchIndex = len(searchResults) - 1
	} else {
		searchIndex--
	}
	highlightCurrentMatch()
}

// == tab completion ==

// Completion of "@path" file references in the input box and the shell input.
//
// The rules a user notices, in order:
//   - "@" starts a token only at the start of the text or after whitespace: an
//     email address or a mention inside a word is prose, not a path reference,
//     so the popup never pops up there.
//   - the popup lists basename-prefix and fuzzy hits from the whole tree, not
//     just paths that start with what was typed, so "@main" finds "cmd/main.go".
//   - a match is inserted as a quoted token when the path contains a separator
//     character, so a file called "my file.png" does not split into two words.
//   - the token is looked up at the cursor as well as at the end of the text,
//     so completing in the middle of a message works.

// completionMaxEntries caps how many directory entries a completion scan
// collects, and completionDepth how deep below the base directory it goes.
const (
	completionMaxEntries = 200
	completionDepth      = 3
)

// completionMaxResults caps how many matches survive scoring and ranking.
const completionMaxResults = 20

// fileCompletion is one entry the popup can offer.
type fileCompletion struct {
	// Path is the path relative to the scanned base directory.
	Path string
	// Dir is true for directories, which are completed slash-terminated so
	// the user can keep typing into them.
	Dir bool
	// Score is the sort key: higher is a better match.
	Score int
}

// insertion is the text that replaces the "@prefix" token when the entry is
// accepted: the path, quoted when it needs to be, and a trailing space after a
// file so the next word can be typed straight away. Directories are left
// without the space and slash-terminated, so they can be completed into.
//
// The "@" itself is not restored: it is only a trigger, so the input ends up
// with the path the command or message actually needs. That also keeps an
// inserted path from being taken for a known_to tag if the tag is set to "@".
func (c fileCompletion) insertion() string {
	p := c.Path
	if c.Dir {
		p += "/"
	}
	// Quote before deciding about the space: the slash belongs inside the
	// quotes, exactly as a shell would take it, so a directory with a space in
	// its name can still be completed into.
	insert := quoteCompletionPath(p)
	if !c.Dir {
		insert += " "
	}
	return insert
}

// quoteCompletionPath wraps a completed path in double quotes when it contains
// a character that would otherwise end the token, so that a path with a space in
// it stays one token instead of two.
func quoteCompletionPath(path string) string {
	if strings.ContainsAny(path, " \t") {
		return `"` + path + `"`
	}
	return path
}

// completionFilter returns where the "@..." token at the cursor starts and the
// part of it the user has typed so far, which is what gets matched against the
// tree and then replaced on accept.
//
// An "@" only starts a token at the beginning of the text or right after a
// boundary, so an email address or a mention inside a word is left alone. A
// quoted token ("my fi) may contain spaces and stays one token, the same way
// the shell keeps a quoted path together.
//
// ok is false when the cursor is not in a completion token.
func completionFilter(text string, cursor int) (start int, filter string, ok bool) {
	if cursor < 0 || cursor > len(text) {
		return 0, "", false
	}
	before := text[:cursor]
	// A quoted token can hold spaces, so it has to be recognised before the
	// search for the boundary that ends an unquoted one.
	if strings.Count(before, `"`)%2 == 1 {
		if q := strings.LastIndexByte(before, '"'); q > 0 && before[q-1] == '@' {
			if at := q - 1; at == 0 || isCompletionBoundary(before[at-1]) {
				return at, before[q+1:], true
			}
		}
	}
	// Otherwise the token is whatever follows the last boundary.
	from := 0
	for i := cursor - 1; i >= 0; i-- {
		if isCompletionBoundary(before[i]) {
			from = i + 1
			break
		}
	}
	token := before[from:]
	if !strings.HasPrefix(token, "@") {
		return 0, "", false
	}
	return from, token[1:], true
}

// isCompletionBoundary reports whether b ends the token before it: whitespace,
// a quote, or one of the wrappers people put a path reference inside.
func isCompletionBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '(', '[', '{', '<', '`', '"':
		return true
	}
	return false
}

// applyCompletion replaces the "@prefix" token in text with the accepted entry,
// quoted when needed. It returns the new text and where the cursor ends up: after
// the inserted token, plus a space for a file so the user can keep typing.
func applyCompletion(text string, cursor int, c fileCompletion) (string, int) {
	start, _, ok := completionFilter(text, cursor)
	if !ok {
		return text, cursor
	}
	insert := c.insertion()
	out := text[:start] + insert + text[cursor:]
	return out, start + len(insert)
}

// scanFiles collects the files and directories below dir that match the
// what-the-user-typed filter, best matches first.
//
// Directories are included (slash-terminated) so a half-typed path can be
// walked one level at a time, as a shell would. The scan is bounded by
// completionDepth and completionMaxEntries so it cannot stall on a large tree.
func scanFiles(dir, filter string) []fileCompletion {
	if dir == "" {
		dir = "."
	}
	// A filter with a slash is a path relative to the base directory (e.g.
	// "docs/wri"). Resolve that directory directly instead of walking the whole
	// tree: a large sibling directory could otherwise use up the walk entry cap
	// before the requested directory is reached.
	if matches, ok := scanPathPrefix(dir, filter); ok {
		return matches
	}
	filter = strings.ToLower(filter)
	var all []fileCompletion
	var walk func(currentDir, relPath string, depth int)
	walk = func(currentDir, relPath string, depth int) {
		if len(all) >= completionMaxEntries || depth > completionDepth {
			return
		}
		entries, err := os.ReadDir(currentDir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if len(all) >= completionMaxEntries {
				return
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			rel := name
			if relPath != "" {
				rel = relPath + "/" + name
			}
			all = append(all, fileCompletion{Path: rel, Dir: entry.IsDir()})
			if entry.IsDir() {
				walk(filepath.Join(currentDir, name), rel, depth+1)
			}
		}
	}
	walk(dir, "", 0)
	matches := make([]fileCompletion, 0, len(all))
	for _, c := range all {
		score := scoreCompletion(c, filter)
		if score <= 0 {
			continue
		}
		c.Score = score
		matches = append(matches, c)
	}
	return rankCompletions(matches)
}

// scanPathPrefix completes a filter that contains a directory part, such as
// "docs/wri". It reads that directory directly and ranks its entries by the
// remaining name prefix, so completing a relative path does not depend on the
// global tree walk reaching that directory before its entry cap fills up.
// ok is false when the filter has no directory part.
func scanPathPrefix(dir, filter string) (matches []fileCompletion, ok bool) {
	slash := strings.LastIndexByte(filter, '/')
	if slash <= 0 {
		return nil, false
	}
	dirPart := filter[:slash]
	nameFilter := strings.ToLower(filter[slash+1:])
	if strings.HasPrefix(dirPart, "/") || dirPart == ".." || strings.HasPrefix(dirPart, "../") {
		return nil, true
	}
	target := filepath.Join(dir, filepath.FromSlash(dirPart))
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, true
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		c := fileCompletion{Path: path.Join(dirPart, name), Dir: entry.IsDir()}
		score := scoreCompletion(fileCompletion{Path: name, Dir: c.Dir}, nameFilter)
		if score <= 0 {
			continue
		}
		c.Score = score
		matches = append(matches, c)
	}
	return rankCompletions(matches), true
}

// rankCompletions sorts matches best-first and applies the result cap.
func rankCompletions(matches []fileCompletion) []fileCompletion {
	slices.SortFunc(matches, func(a, b fileCompletion) int {
		if c := b.Score - a.Score; c != 0 {
			return c
		}
		// Shallower first, then shorter, then alphabetical: within a score
		// band the entry closest to the base directory is the likelier one.
		if c := strings.Count(a.Path, "/") - strings.Count(b.Path, "/"); c != 0 {
			return c
		}
		if c := len(a.Path) - len(b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	if len(matches) > completionMaxResults {
		matches = matches[:completionMaxResults]
	}
	return matches
}

// scoreCompletion ranks one entry against the typed filter. It returns 0 when
// the entry does not match at all.
//
// Basename hits rank above matches that only occur deeper in the path, and
// directories get a bonus while the filter is still being typed so a
// half-written path leads somewhere instead of filling up with leaf files.
func scoreCompletion(c fileCompletion, filter string) int {
	name := strings.ToLower(path.Base(c.Path))
	full := strings.ToLower(c.Path)
	score := 0
	switch {
	case filter == "":
		score = 1
	case name == filter:
		score = 100
	case strings.HasPrefix(name, filter):
		score = 80
	case strings.Contains(name, filter):
		score = 50
	case strings.Contains(full, filter):
		score = 30
	default:
		// Last resort: a fuzzy subsequence match, the way editors offer
		// "srch" for "searchFiles.go". Only worth trying while the filter is
		// short enough to stay specific.
		if len(filter) >= 2 && len(filter) <= 8 && isSubsequence(filter, full) {
			score = 10
		}
	}
	if score == 0 {
		return 0
	}
	if c.Dir {
		score += 10
	}
	return score
}

// isSubsequence reports whether every rune of needle appears in haystack in
// order. Both are expected lowercased by the caller. Comparison is by rune so
// a filter with a non-ASCII character matches the same way an ASCII one does.
func isSubsequence(needle, haystack string) bool {
	need := []rune(needle)
	if len(need) == 0 {
		return true
	}
	i := 0
	for _, r := range haystack {
		if r == need[i] {
			i++
			if i == len(need) {
				return true
			}
		}
	}
	return false
}

// models logic that is too complex for models package
func MsgToText(i int, m *models.RoleMsg) string {
	var contentStr string
	var imageIndicators []string
	if !m.HasContentParts {
		contentStr = m.Content
	} else {
		var textParts []string
		for _, part := range m.ContentParts {
			switch p := part.(type) {
			case models.TextContentPart:
				if p.Type == "text" {
					textParts = append(textParts, p.Text)
				}
			case models.ImageContentPart:
				displayPath := p.Path
				if displayPath == "" {
					displayPath = "image"
				} else {
					displayPath = extractDisplayPath(displayPath, cfg.FilePickerDir)
				}
				imageIndicators = append(imageIndicators, fmt.Sprintf("[orange::i][image: %s][-:-:-]", displayPath))
			case map[string]any:
				if partType, exists := p["type"]; exists {
					switch partType {
					case "text":
						if textVal, textExists := p["text"]; textExists {
							if textStr, isStr := textVal.(string); isStr {
								textParts = append(textParts, textStr)
							}
						}
					case "image_url":
						var displayPath string
						if pathVal, pathExists := p["path"]; pathExists {
							if pathStr, isStr := pathVal.(string); isStr && pathStr != "" {
								displayPath = extractDisplayPath(pathStr, cfg.FilePickerDir)
							}
						}
						if displayPath == "" {
							displayPath = "image"
						}
						imageIndicators = append(imageIndicators, fmt.Sprintf("[orange::i][image: %s][-:-:-]", displayPath))
					}
				}
			}
		}
		contentStr = strings.Join(textParts, " ") + " "
	}
	contentStr, _ = strings.CutPrefix(contentStr, m.Role+":")
	icon := fmt.Sprintf("(%d) <%s>: ", i, m.Role)
	var finalContent strings.Builder
	if len(imageIndicators) > 0 {
		for _, indicator := range imageIndicators {
			finalContent.WriteString(indicator)
			finalContent.WriteString("\n")
		}
	}
	finalContent.WriteString(contentStr)
	if m.Stats != nil {
		fmt.Fprintf(&finalContent, "\n[gray::i][%d tok, %.1fs, %.1f t/s][-:-:-]", m.Stats.Tokens, m.Stats.Duration, m.Stats.TokensPerSec)
	}
	textMsg := fmt.Sprintf("[-:-:b]%s[-:-:-]\n%s\n", icon, finalContent.String())
	return strings.ReplaceAll(textMsg, "\n\n", "\n")
}

// extractDisplayPath returns a path suitable for display, potentially relative to imageBaseDir
func extractDisplayPath(p, bp string) string {
	if p == "" {
		return ""
	}
	// If base directory is set, try to make path relative to it
	if bp != "" {
		if rel, err := filepath.Rel(bp, p); err == nil {
			// Check if relative path doesn't start with ".." (meaning it's within base dir)
			// If it starts with "..", we might still want to show it as relative
			// but for now we show full path if it goes outside base dir
			if !strings.HasPrefix(rel, "..") {
				p = rel
			}
		}
	}
	// Truncate long paths to last 60 characters if needed
	if len(p) > 60 {
		return "..." + p[len(p)-60:]
	}
	return p
}

func getValidKnowToRecipient(msg *models.RoleMsg) (string, bool) {
	if cfg == nil || !cfg.CharSpecificContextEnabled {
		return "", false
	}
	// case where all roles are in the tag => public message
	cr := listChatRoles()
	slices.Sort(cr)
	slices.Sort(msg.KnownTo)
	if slices.Equal(cr, msg.KnownTo) {
		logger.Info("got msg with tag mentioning every role")
		return "", false
	}
	// Check each character in the KnownTo list
	for _, recipient := range msg.KnownTo {
		if recipient == msg.Role || recipient == cfg.ToolRole {
			// weird cases, skip
			continue
		}
		// Skip if this is the user character (user handles their own turn)
		// If user is in KnownTo, stop processing - it's the user's turn
		if recipient == cfg.UserRole || recipient == cfg.WriteNextMsgAs {
			return "", false
		}
		return recipient, true
	}
	return "", false
}

// triggerPrivateMessageResponses checks if a message was sent privately to specific characters
// and triggers those non-user characters to respond
func triggerPrivateMessageResponses(msg *models.RoleMsg) {
	recipient, ok := getValidKnowToRecipient(msg)
	if !ok || recipient == "" {
		return
	}
	// Trigger the recipient character to respond
	triggerMsg := recipient + ":\n"
	// Send empty message so LLM continues naturally from the conversation
	crr := &models.ChatRoundReq{
		UserMsg: triggerMsg,
		Role:    recipient,
		Resume:  true,
	}
	fmt.Fprintf(textView, "\n[-:-:b](%d) ", len(chatBody.Messages))
	fmt.Fprint(textView, roleToIcon(recipient))
	fmt.Fprint(textView, "[-:-:-]\n")
	enqueueChatRound(crr)
}

func GetCardByRole(role string) *models.CharCard {
	cardID, ok := roleToID[role]
	if !ok {
		return nil
	}
	return sysMap[cardID]
}

// notifySendFunc is a package variable so tests can capture notifications.
var notifySendFunc = notifySend

func notifySend(topic, message string) error {
	// Sanitize message to remove control characters that notify-send doesn't handle
	sanitized := strings.Map(func(r rune) rune {
		if r < 32 && r != '\t' {
			return -1
		}
		return r
	}, message)
	// Truncate if too long
	if len(sanitized) > 200 {
		sanitized = sanitized[:197] + "..."
	}
	cmd := exec.Command("notify-send", topic, sanitized)
	return cmd.Run()
}

// responseNotificationPreview turns the final assistant text into a compact
// one-line notification body, dropping thinking blocks and collapsing whitespace.
func responseNotificationPreview(text string) string {
	plain := models.ThinkRE.ReplaceAllString(text, " ")
	plain = strings.Join(strings.Fields(plain), " ")
	if plain == "" {
		return "response complete"
	}
	const maxRunes = 180
	if runes := []rune(plain); len(runes) > maxRunes {
		return string(runes[:maxRunes-3]) + "..."
	}
	return plain
}

// notifyFinalResponse notifies the user once an assistant turn has actually
// finished (no tool call or AutoTurn continuation follows it).
func notifyFinalResponse(text string) {
	showToast("response complete", responseNotificationPreview(text))
}

type TermGeometry struct {
	X, Y, Width, Height int
	Cols, Rows          int
}

func getTerminalGeometry() (TermGeometry, error) {
	var geom TermGeometry
	out, err := exec.Command("xdotool", "getactivewindow").Output()
	if err != nil {
		return TermGeometry{}, err
	}
	winID := strings.TrimSpace(string(out))
	if winID == "0" {
		return TermGeometry{}, errors.New("no active window")
	}
	out, err = exec.Command("xdotool", "getwindowgeometry", winID).Output()
	if err != nil {
		return TermGeometry{}, err
	}
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		if strings.Contains(line, "Position:") {
			_, _ = fmt.Sscanf(line, " Position: %d,%d", &geom.X, &geom.Y)
		} else if strings.Contains(line, "Geometry:") {
			_, _ = fmt.Sscanf(line, " Geometry: %dx%d", &geom.Width, &geom.Height)
		}
	}
	if geom.Width == 0 || geom.Height == 0 {
		return TermGeometry{}, errors.New("invalid window geometry")
	}
	// Use terminal size captured at init time
	if termCols > 0 && termRows > 0 {
		geom.Cols = termCols
		geom.Rows = termRows
	}
	// Fallback to env vars
	if geom.Cols == 0 || geom.Rows == 0 {
		if cols := os.Getenv("COLUMNS"); cols != "" {
			if n, err := strconv.Atoi(cols); err == nil && n > 0 {
				geom.Cols = n
			}
		}
		if rows := os.Getenv("LINES"); rows != "" {
			if n, err := strconv.Atoi(rows); err == nil && n > 0 {
				geom.Rows = n
			}
		}
	}
	// Fallback to stty
	if geom.Cols == 0 || geom.Rows == 0 {
		out, err := exec.Command("stty", "size").Output()
		logger.Warn("stty result", "error", err, "output", string(out))
		if err == nil {
			trimmed := strings.TrimSpace(string(out))
			if trimmed != "" {
				_, _ = fmt.Sscanf(trimmed, "%d %d", &geom.Rows, &geom.Cols)
			}
		}
	}
	if geom.Cols == 0 || geom.Rows == 0 {
		logger.Warn("terminal geometry check", "cols", geom.Cols, "rows", geom.Rows, "termCols", termCols, "termRows", termRows)
		return TermGeometry{}, errors.New("invalid terminal size")
	}
	return geom, nil
}

func cellToPixel(cellX, cellY int, geom TermGeometry) (pixelX, pixelY int) {
	cellWidth := geom.Width / geom.Cols
	cellHeight := geom.Height / geom.Rows
	return geom.X + cellX*cellWidth, geom.Y + cellY*cellHeight
}

func rollReqToRollResult(rr string) string {
	res := strings.Split(rr, " ")
	if len(res) < 2 {
		return ""
	}
	maxNum, err := strconv.ParseInt(res[1], 10, 64)
	if err != nil || maxNum < 1 {
		return ""
	}
	roll := rand.Int64N(maxNum) + 1
	return fmt.Sprintf("roll of %d; result is %d", maxNum, roll)
}

// stripOverlappingPrefix removes the prefix of newPart that overlaps with the
// suffix of existing. This prevents duplication when resuming generation via the
// chat endpoint, where models often echo the end of the previous assistant
// message before continuing.
func stripOverlappingPrefix(existing, newPart string) string {
	if existing == "" || newPart == "" {
		return newPart
	}
	// Check up to the last 500 characters of existing for overlap
	overlap := existing
	if len(overlap) > 500 {
		overlap = overlap[len(overlap)-500:]
	}
	// Find the longest suffix of overlap that matches a prefix of newPart
	bestLen := 0
	for end := len(overlap); end >= 0; end-- {
		suffix := overlap[end:]
		if strings.HasPrefix(newPart, suffix) && len(suffix) > bestLen {
			bestLen = len(suffix)
		}
	}
	if bestLen > 0 {
		return newPart[bestLen:]
	}
	return newPart
}

// modal centers p on the screen: width and height are p's size in columns and
// rows. Two layers of spacers (proportional nils) do the centering, so callers
// only pick a size.
//
// Every popup used to carry its own copy of this spacer dance; one helper keeps
// them geometrically identical.
func modal(p tview.Primitive, width, height int) tview.Primitive {
	return tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(p, height, 1, true).
			AddItem(nil, 0, 1, false), width, 1, true).
		AddItem(nil, 0, 1, false)
}
