package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// Entry is one CloudEvents 1.0 record in the hash-chained audit log.
type Entry struct {
	SpecVersion   string `json:"specversion"`
	ID            string `json:"id"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	Time          string `json:"time"`
	Seq           int64  `json:"seq"`
	Timestamp     string `json:"timestamp"`
	EventType     string `json:"eventType"`
	Actor         string `json:"actor"`
	TaskID        string `json:"taskId"`
	PayloadHash   string `json:"payloadHash"`
	PrevEntryHash string `json:"prevEntryHash"`
	EntryHash     string `json:"entryHash"`
}

// Result is the walk from genesis to the current head.
type Result struct {
	Intact          bool   `json:"intact"`
	EntriesVerified int    `json:"entriesVerified"`
	HeadHash        string `json:"headHash"`
	BrokenAt        int64  `json:"brokenAt,omitempty"`
}

// Chain is an append-only JSONL audit log. The hash covers seq, timestamp, payloadHash, and prevEntryHash.
type Chain struct {
	mu      sync.Mutex
	entries []Entry
	path    string
}

func New(path string) *Chain {
	return &Chain{path: path}
}

func (c *Chain) Append(eventType, actor, taskID string, payload any) (Entry, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Entry{}, err
	}
	sum := sha256.Sum256(raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := ""
	if n := len(c.entries); n > 0 {
		prev = c.entries[n-1].EntryHash
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	seq := int64(len(c.entries) + 1)
	entry := Entry{
		SpecVersion:   "1.0",
		ID:            fmt.Sprintf("%d", seq),
		Source:        "nexus402://orchestrator",
		Type:          "io.nexus402." + eventType,
		Time:          now,
		Seq:           seq,
		Timestamp:     now,
		EventType:     eventType,
		Actor:         actor,
		TaskID:        taskID,
		PayloadHash:   hex.EncodeToString(sum[:]),
		PrevEntryHash: prev,
	}
	entry.EntryHash = Hash(entry.Seq, entry.Timestamp, entry.PayloadHash, entry.PrevEntryHash)
	c.entries = append(c.entries, entry)
	if c.path != "" {
		line, err := json.Marshal(entry)
		if err != nil {
			return Entry{}, err
		}
		file, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return Entry{}, err
		}
		_, err = file.Write(append(line, '\n'))
		_ = file.Close()
		if err != nil {
			return Entry{}, err
		}
	}
	return entry, nil
}

func (c *Chain) Restore(entries []Entry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append([]Entry(nil), entries...)
}

func (c *Chain) Entries(limit int) []Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit <= 0 || limit > len(c.entries) {
		limit = len(c.entries)
	}
	start := len(c.entries) - limit
	out := make([]Entry, limit)
	copy(out, c.entries[start:])
	return out
}

func (c *Chain) Verify() Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := make([]string, len(c.entries))
	for i, entry := range c.entries {
		raw, _ := json.Marshal(entry)
		lines[i] = string(raw)
	}
	return VerifyLines(lines)
}

func VerifyLines(lines []string) Result {
	var previous string
	verified := 0
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return Result{BrokenAt: int64(i + 1)}
		}
		expectedSeq := int64(verified + 1)
		if entry.Seq != expectedSeq {
			return Result{EntriesVerified: verified, HeadHash: previous, BrokenAt: expectedSeq}
		}
		want := Hash(entry.Seq, entry.Timestamp, entry.PayloadHash, entry.PrevEntryHash)
		if entry.PrevEntryHash != previous || entry.EntryHash != want {
			return Result{EntriesVerified: verified, HeadHash: previous, BrokenAt: entry.Seq}
		}
		previous = entry.EntryHash
		verified++
	}
	return Result{Intact: true, EntriesVerified: verified, HeadHash: previous}
}

func Hash(seq int64, timestamp, payloadHash, prev string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s", seq, timestamp, payloadHash, prev)))
	return hex.EncodeToString(sum[:])
}
