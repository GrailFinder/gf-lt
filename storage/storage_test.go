package storage

import (
	"fmt"
	"gf-lt/models"
	"log/slog"
	"os"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	"github.com/jmoiron/sqlx"
)

func TestMemories(t *testing.T) {
	db, err := sqlx.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("Failed to open SQLite in-memory database: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS memories (
    agent TEXT NOT NULL,
    topic TEXT NOT NULL,
    mind TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (agent, topic)
);`)
	if err != nil {
		t.Fatalf("Failed to create chat table: %v", err)
	}
	provider := ProviderSQL{
		db:     db,
		logger: slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
	// Create a sample memory for testing
	sampleMemory := models.Memory{
		Agent:     "testAgent",
		Topic:     "testTopic",
		Mind:      "testMind",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	sampleMemoryRewrite := models.Memory{
		Agent: "testAgent",
		Topic: "testTopic",
		Mind:  "same topic, new mind",
	}
	cases := []struct {
		memories []models.Memory
	}{
		{memories: []models.Memory{sampleMemory, sampleMemoryRewrite}},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("run_%d", i), func(t *testing.T) {
			// Recall topics: get no rows
			topics, err := provider.RecallTopics(tc.memories[0].Agent)
			if err != nil {
				t.Fatalf("Failed to recall topics: %v", err)
			}
			if len(topics) != 0 {
				t.Fatalf("Expected no topics, got: %v", topics)
			}
			// Memorise
			_, err = provider.Memorise(&tc.memories[0])
			if err != nil {
				t.Fatalf("Failed to memorise: %v", err)
			}
			// Recall topics: has topics
			topics, err = provider.RecallTopics(tc.memories[0].Agent)
			if err != nil {
				t.Fatalf("Failed to recall topics: %v", err)
			}
			if len(topics) == 0 {
				t.Fatalf("Expected topics, got none")
			}
			// Recall
			content, err := provider.Recall(tc.memories[0].Agent, tc.memories[0].Topic)
			if err != nil {
				t.Fatalf("Failed to recall: %v", err)
			}
			if content != tc.memories[0].Mind {
				t.Fatalf("Expected content: %v, got: %v", tc.memories[0].Mind, content)
			}
			// rewrite mind of same agent-topic
			newMem, err := provider.Memorise(&tc.memories[1])
			if err != nil {
				t.Fatalf("Failed to memorise: %v", err)
			}
			if newMem.Mind == tc.memories[0].Mind {
				t.Fatalf("Failed to change mind: %v", newMem.Mind)
			}
		})
	}
}

func TestChatHistory(t *testing.T) {
	// Create an in-memory SQLite database
	db, err := sqlx.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("Failed to open SQLite in-memory database: %v", err)
	}
	defer db.Close()
	// Create the chat table
	_, err = db.Exec(`
		CREATE TABLE chats (
	    id INTEGER PRIMARY KEY AUTOINCREMENT,
	    name TEXT NOT NULL,
	    msgs TEXT NOT NULL, 
	    agent TEXT NOT NULL,
	    cwd TEXT NOT NULL DEFAULT '',
	    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`)
	if err != nil {
		t.Fatalf("Failed to create chat table: %v", err)
	}
	// Initialize the ProviderSQL struct
	provider := ProviderSQL{db: db}
	// List chats (should be empty)
	chats, err := provider.ListChats()
	if err != nil {
		t.Fatalf("Failed to list chats: %v", err)
	}
	if len(chats) != 0 {
		t.Errorf("Expected 0 chats, got %d", len(chats))
	}
	// Upsert a chat
	chat := &models.Chat{
		ID:        1,
		Name:      "Test Chat",
		Msgs:      "Hello World",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	updatedChat, err := provider.UpsertChat(chat)
	if err != nil {
		t.Fatalf("Failed to upsert chat: %v", err)
	}
	if updatedChat == nil {
		t.Errorf("Expected non-nil chat after upsert")
	}
	// Get chat by ID
	fetchedChat, err := provider.GetChatByID(chat.ID)
	if err != nil {
		t.Fatalf("Failed to get chat by ID: %v", err)
	}
	if fetchedChat == nil {
		t.Errorf("Expected non-nil chat after get")
	}
	if fetchedChat.Name != chat.Name {
		t.Errorf("Expected chat name %s, got %s", chat.Name, fetchedChat.Name)
	}
	// The starting dir travels with the chat.
	chat.Cwd = "/tmp/project-a"
	chat.Msgs = "Hello World"
	if _, err := provider.UpsertChat(chat); err != nil {
		t.Fatalf("Failed to upsert chat cwd: %v", err)
	}
	fetchedChat, err = provider.GetChatByID(chat.ID)
	if err != nil {
		t.Fatalf("Failed to get chat by ID: %v", err)
	}
	if fetchedChat.Cwd != "/tmp/project-a" {
		t.Errorf("Expected cwd %q, got %q", "/tmp/project-a", fetchedChat.Cwd)
	}
	// Resuming a chat from another dir must not move its starting dir.
	chat.Cwd = "/tmp/project-b"
	if _, err := provider.UpsertChat(chat); err != nil {
		t.Fatalf("Failed to upsert chat cwd: %v", err)
	}
	fetchedChat, err = provider.GetChatByID(chat.ID)
	if err != nil {
		t.Fatalf("Failed to get chat by ID: %v", err)
	}
	if fetchedChat.Cwd != "/tmp/project-a" {
		t.Errorf("Expected cwd to stay %q, got %q", "/tmp/project-a", fetchedChat.Cwd)
	}
	// List chats (should contain the upserted chat)
	chats, err = provider.ListChats()
	if err != nil {
		t.Fatalf("Failed to list chats: %v", err)
	}
	if len(chats) != 1 {
		t.Errorf("Expected 1 chat, got %d", len(chats))
	}
	// Remove chat
	err = provider.RemoveChat(chat.ID)
	if err != nil {
		t.Fatalf("Failed to remove chat: %v", err)
	}
	// List chats (should be empty again)
	chats, err = provider.ListChats()
	if err != nil {
		t.Fatalf("Failed to list chats: %v", err)
	}
	if len(chats) != 0 {
		t.Errorf("Expected 0 chats, got %d", len(chats))
	}
}

func TestLastChatFiltersByCwd(t *testing.T) {
	db, err := sqlx.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("Failed to open SQLite in-memory database: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE chats (
	    id INTEGER PRIMARY KEY AUTOINCREMENT,
	    name TEXT NOT NULL,
	    msgs TEXT NOT NULL,
	    agent TEXT NOT NULL,
	    cwd TEXT NOT NULL DEFAULT '',
	    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`)
	if err != nil {
		t.Fatalf("Failed to create chat table: %v", err)
	}
	provider := ProviderSQL{db: db}
	base := time.Now()
	chats := []*models.Chat{
		{ID: 1, Name: "a-old", Msgs: "[]", Agent: "agent-a", Cwd: "/tmp/dir-a", CreatedAt: base, UpdatedAt: base},
		{ID: 2, Name: "b-old", Msgs: "[]", Agent: "agent-b", Cwd: "/tmp/dir-a", CreatedAt: base, UpdatedAt: base.Add(time.Minute)},
		{ID: 3, Name: "a-new", Msgs: "[]", Agent: "agent-a", Cwd: "/tmp/dir-a", CreatedAt: base, UpdatedAt: base.Add(2 * time.Minute)},
		{ID: 4, Name: "a-other", Msgs: "[]", Agent: "agent-a", Cwd: "/tmp/dir-b", CreatedAt: base, UpdatedAt: base.Add(3 * time.Minute)},
	}
	for _, c := range chats {
		if _, err := provider.UpsertChat(c); err != nil {
			t.Fatalf("Failed to upsert chat %q: %v", c.Name, err)
		}
	}
	got, err := provider.GetLastChatByAgentAndCwd("agent-a", "/tmp/dir-a")
	if err != nil {
		t.Fatalf("GetLastChatByAgentAndCwd: %v", err)
	}
	if got.Name != "a-new" {
		t.Errorf("GetLastChatByAgentAndCwd = %q, want a-new", got.Name)
	}
	if _, err := provider.GetLastChatByAgentAndCwd("agent-a", "/tmp/empty"); err == nil {
		t.Error("GetLastChatByAgentAndCwd should fail for a dir with no chats")
	}
	got, err = provider.GetLastChatByCwd("/tmp/dir-a")
	if err != nil {
		t.Fatalf("GetLastChatByCwd: %v", err)
	}
	if got.Name != "a-new" {
		t.Errorf("GetLastChatByCwd = %q, want a-new", got.Name)
	}
	got, err = provider.GetLastChatByCwd("/tmp/dir-b")
	if err != nil {
		t.Fatalf("GetLastChatByCwd(dir-b): %v", err)
	}
	if got.Name != "a-other" {
		t.Errorf("GetLastChatByCwd(dir-b) = %q, want a-other", got.Name)
	}
}

// Migrations are re-executed on every start, so opening the same database twice
// must not fail: 006_add_chat_cwd uses ALTER TABLE ... ADD COLUMN, which SQLite
// cannot spell idempotently.
func TestMigrateIsRerunnable(t *testing.T) {
	dbPath := t.TempDir() + "/migrate.db"
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	for i := 0; i < 3; i++ {
		provider := NewProviderSQL(dbPath, logger)
		if provider == nil {
			t.Fatalf("boot %d: NewProviderSQL returned nil (migration failed)", i)
		}
		cols, err := provider.GetTableColumns("chats")
		if err != nil {
			t.Fatalf("boot %d: failed to read chats columns: %v", i, err)
		}
		found := false
		for _, c := range cols {
			if c.Name == "cwd" {
				found = true
			}
		}
		if !found {
			t.Fatalf("boot %d: chats has no cwd column: %+v", i, cols)
		}
		provider.DB().Close()
	}
}
