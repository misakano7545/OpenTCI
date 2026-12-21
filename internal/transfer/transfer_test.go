package transfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCelinkUnicastRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	outDir := t.TempDir()
	data := bytes.Repeat([]byte("OpenTCI-celink-payload-"), 500)
	src := filepath.Join(srcDir, "image.qcow2")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	recv, err := Listen("", 0, outDir)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer recv.Close()
	_, port, _ := net.SplitHostPort(recv.Addr())
	sender, err := NewSender("", 0, []string{net.JoinHostPort("127.0.0.1", port)})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	defer sender.Close()
	sender.ChunkSize = 1400
	go func() {
		if err := sender.SendFile(context.Background(), src, "image.qcow2"); err != nil {
			t.Errorf("SendFile: %v", err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := recv.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	body, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, data) {
		t.Fatalf("payload mismatch: got %d want %d bytes", len(body), len(data))
	}
	if got.Size != int64(len(data)) || got.SHA256 == "" {
		t.Fatalf("unexpected result: %+v", got)
	}
	// The receiver finishes as soon as the last chunk lands; wait for the
	// sender goroutine to complete before defer closes its socket.
	var sent, total int64
	var done bool
	for deadline := time.Now().Add(3 * time.Second); ; {
		sent, total, done = sender.Stats()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !done || sent != total || total != int64(len(data)) {
		t.Fatalf("sender stats sent=%d total=%d done=%v", sent, total, done)
	}
}

func TestCelinkRejectsBadGroup(t *testing.T) {
	if _, err := NewSender("", 0, nil); err == nil {
		t.Fatal("expected error without group or targets")
	}
	if _, err := NewSender("192.168.1.1", 47777, nil); err == nil {
		t.Fatal("expected error for non-multicast group")
	}
}

func TestP2PFetchFromMultipleSeeds(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, 3*1024*1024+333)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "base.qcow2")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest, err := BuildManifest(src, 256*1024)
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}
	if manifest.Size != int64(len(data)) || len(manifest.Chunks) != 13 {
		t.Fatalf("manifest size=%d chunks=%d", manifest.Size, len(manifest.Chunks))
	}
	seedA := httptest.NewServer(Handler(manifest, src))
	defer seedA.Close()
	seedB := httptest.NewServer(Handler(manifest, src))
	defer seedB.Close()

	out := filepath.Join(t.TempDir(), "downloads", "base.qcow2")
	var lastDone int64
	m, err := Fetch(context.Background(), FetchOptions{
		Seeds:       []string{seedA.URL, seedB.URL},
		OutPath:     out,
		Concurrency: 4,
		OnProgress:  func(done, total int64) { lastDone = done },
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if m.ID != manifest.ID {
		t.Fatalf("manifest ID mismatch")
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("download mismatch")
	}
	if lastDone != int64(len(data)) {
		t.Fatalf("progress done=%d want %d", lastDone, len(data))
	}

	// Corrupt seed falls back to the healthy seed.
	corruptPath := filepath.Join(dir, "corrupt.qcow2")
	bad := append([]byte(nil), data...)
	for i := 0; i < 100 && i < len(bad); i++ {
		bad[i] ^= 0xff
	}
	if err := os.WriteFile(corruptPath, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	corrupt := httptest.NewServer(Handler(manifest, corruptPath))
	defer corrupt.Close()
	out2 := filepath.Join(t.TempDir(), "ok.qcow2")
	if _, err := Fetch(context.Background(), FetchOptions{Seeds: []string{corrupt.URL, seedA.URL}, OutPath: out2, Concurrency: 2}); err != nil {
		t.Fatalf("fetch with corrupt seed: %v", err)
	}
	got2, _ := os.ReadFile(out2)
	if !bytes.Equal(got2, data) {
		t.Fatal("fallback download mismatch")
	}

	// A single corrupt seed must fail with a hash mismatch error.
	_, err = Fetch(context.Background(), FetchOptions{Seeds: []string{corrupt.URL}, OutPath: filepath.Join(t.TempDir(), "x")})
	if err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("expected hash mismatch error, got %v", err)
	}
}
