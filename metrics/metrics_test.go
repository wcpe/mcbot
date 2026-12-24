package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecorderWritesJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.jsonl")
	recorder, err := NewRecorder(path)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	recorder.Record("bot-1", "login_ok", "")
	if err := recorder.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var event Event
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &event); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if event.Bot != "bot-1" || event.Kind != "login_ok" {
		t.Fatalf("event=%+v", event)
	}
}
