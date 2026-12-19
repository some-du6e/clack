package taut

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedConfigEditCanBeRetried(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	set := func(value string) error {
		return c.edit("p", func(b map[string]json.RawMessage) { b["enabled"] = json.RawMessage(value) })
	}
	if err := set("true"); err != nil {
		t.Fatal(err)
	}
	c.path = filepath.Dir(path) // a directory cannot be replaced by a file
	if set("false") == nil || c.remove("p") == nil {
		t.Fatal("expected write failures")
	}
	if got := string(c.block("p")["enabled"]); got != "true" {
		t.Fatalf("failed edit changed value to %q", got)
	}
	c.path = path
	if err := set("false"); err != nil {
		t.Fatal(err)
	}
	saved, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(saved.block("p")["enabled"]); got != "false" {
		t.Fatalf("retry persisted %q", got)
	}
}

func TestFlushRetriesFailedDataAndSecrets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	d := newDataStore(dir)
	d.write("plugin:p:storage", "key", "val")
	d.writeSecret("secret", "saved")
	if d.flush() == nil {
		t.Fatal("expected flush to fail")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := d.flush(); err != nil {
		t.Fatal(err)
	}
	fresh := newDataStore(dir)
	if v, ok := fresh.read("plugin:p:storage", "key"); !ok || v != "val" {
		t.Fatalf("retry lost data %q", v)
	}
	if v, ok := fresh.readSecret("secret"); !ok || v != "saved" {
		t.Fatalf("retry lost secret %q", v)
	}
}
