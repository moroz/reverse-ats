package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/moroz/reverse-ats/internal/model"
)

func TestUnixSocketSharedStore(t *testing.T) {
	host, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	host.notifyCh = make(chan struct{}, 4)

	sockPath := filepath.Join(t.TempDir(), "jobhunt.sock")
	if len(sockPath) > 95 {
		sockPath = filepath.Join(os.TempDir(), "jobhunt-test-shared.sock")
		t.Cleanup(func() { _ = os.Remove(sockPath) })
	}

	// Simulate a stale socket file left behind by a crashed process.
	if err := os.WriteFile(sockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	closeSock, err := host.ServeUnixSocket(sockPath)
	if err != nil {
		t.Fatalf("ServeUnixSocket failed: %v", err)
	}
	defer closeSock()

	// Verify 0600 permissions on the socket.
	info, err := os.Stat(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 socket permissions, got %o", perm)
	}

	// Connect client over the Unix socket.
	client, err := openUnixSocketStore(sockPath, false)
	if err != nil {
		t.Fatalf("openUnixSocketStore failed: %v", err)
	}
	defer client.Close()

	// 1. Write via client -> visible on host & triggers NotifyWrite.
	id1, merged, err := client.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/elixir-1",
		Company: "Tellent",
		Title:   "Senior Backend Developer",
		Status:  model.StatusShortlisted,
	})
	if err != nil || merged || id1 == 0 {
		t.Fatalf("CreateManualJob over socket: id=%d merged=%v err=%v", id1, merged, err)
	}
	id2, _, err := client.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/go-2",
		Company: "Driftrock",
		Title:   "Senior Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-host.notifyCh:
	case <-time.After(time.Second):
		t.Fatalf("expected NotifyWrite on host after client write")
	}

	// 2. Transactional SetQueue via client.
	if _, err := client.SetQueue([]int64{id2, id1}); err != nil {
		t.Fatalf("SetQueue over socket: %v", err)
	}
	next, err := client.ListNextQueue(5, false)
	if err != nil || len(next) != 2 || next[0].ID != id2 || next[1].ID != id1 {
		t.Fatalf("ListNextQueue over socket: got %+v, err %v", next, err)
	}

	// 3. UpsertApplication + GetJobDetail + SetStatus + AddJobNote.
	alias := "driftrock@moroz.dev"
	ask := "€95,000"
	if _, err := client.UpsertApplication(id2, ApplicationPatch{
		EmailAlias: &alias,
		SalaryAsk:  &ask,
	}); err != nil {
		t.Fatalf("UpsertApplication over socket: %v", err)
	}
	if err := client.AddJobNote(id2, "good match", "cli"); err != nil {
		t.Fatalf("AddJobNote over socket: %v", err)
	}
	detail, err := host.GetJobDetail(id2)
	if err != nil || detail == nil || detail.Application == nil {
		t.Fatalf("host.GetJobDetail: detail=%+v err=%v", detail, err)
	}
	if detail.Application.EmailAlias == nil || *detail.Application.EmailAlias != alias {
		t.Fatalf("unexpected email alias: %+v", detail.Application)
	}

	// 4. Explicit transaction rollback via client leaves host unchanged.
	tx, err := client.DB.Begin()
	if err != nil {
		t.Fatalf("Begin over socket: %v", err)
	}
	if _, err := tx.Exec("UPDATE jobs SET status = 'applied' WHERE id = ?", id1); err != nil {
		t.Fatalf("Exec in tx: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback over socket: %v", err)
	}
	d1, err := client.GetJobDetail(id1)
	if err != nil || d1.Status != model.StatusShortlisted {
		t.Fatalf("expected rollback to keep shortlisted, got status=%v err=%v", d1, err)
	}

	// 5. Binary BLOB round-trip (encrypted_email in inbox_items).
	blob := []byte{0x00, 0x01, 0xfe, 0xff, 0x42, 0x13, 0x37}
	_, err = client.DB.Exec(
		`INSERT INTO inbox_items (message_hash, job_id, company, title, label, confidence, evidence, received_at, archived, action_state, created_at, encrypted_email, matched_via)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 'open', ?, ?, 'alias')`,
		"hash-1", id1, "Tellent", "Senior Backend Developer", "received", "high", "test", "2026-12-12T10:00:00Z", "2026-12-12T10:00:00Z", blob,
	)
	if err != nil {
		t.Fatalf("INSERT blob over socket: %v", err)
	}
	var gotBlob []byte
	if err := client.DB.QueryRow(`SELECT encrypted_email FROM inbox_items WHERE message_hash = ?`, "hash-1").Scan(&gotBlob); err != nil {
		t.Fatalf("SELECT blob over socket: %v", err)
	}
	if !bytes.Equal(gotBlob, blob) {
		t.Fatalf("blob mismatch: got %x want %x", gotBlob, blob)
	}

	// 6. Cleanup removes socket file.
	closeSock()
	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket to be removed after closeSock, stat err=%v", err)
	}
}
