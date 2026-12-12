package models

import "regexp"

const (
	LoadedMark        = "(loaded) "
	ToolRespMultyType = "multimodel_content"
	DefaultFirstMsg   = "Hello! What can I do for you?"
	BasicSysMsg       = "Large Language Model that helps user with any of his requests."
)

type APIType int

const (
	APITypeChat APIType = iota
	APITypeCompletion
)

var (
	ToolCallRE       = regexp.MustCompile(`__tool_call__\s*([\s\S]*?)__tool_call__`)
	QuotesRE         = regexp.MustCompile(`(".*?")`)
	StarRE           = regexp.MustCompile(`(\*.*?\*)`)
	ThinkRE          = regexp.MustCompile(`(?s)<think>.*?</think>`)
	CodeBlockRE      = regexp.MustCompile(`(?s)\x60{3}(?:.*?)\n(.*?)\n\s*\x60{3}\s*`)
	CodeBlockLeftRE  = regexp.MustCompile(`(?s)\x60{3}(?:.*?)\n`)
	SingleBacktickRE = regexp.MustCompile(`\x60([^\x60]*)\x60`)
	RoleRE           = regexp.MustCompile(`^(\w+):`)
	RollRE           = regexp.MustCompile(`/roll \d+`)
	// HeaderRE matches a Markdown ATX heading line ("## Title"). Two hashes or
	// more are required on purpose: a single "# " is also how shell comments
	// look, and tool output is full of them, so styling those would turn every
	// commented script into a wall of headings. The hashes must be followed by
	// space or end of line, so "#1" is left alone; trailing closing hashes
	// ("## Title ##") are optional in the spec and captured for stripping.
	HeaderRE = regexp.MustCompile(`^ {0,3}(#{2,6})(?:[ \t]+(.*?))?[ \t]*$`)
)

var (
	SysLabels = []string{"assistant"}
)
