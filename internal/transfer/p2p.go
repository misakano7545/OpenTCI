package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Chunk describes one slice of a transferable file.
type Chunk struct {
	Index  int    `json:"index"`
	Offset int64  `json:"offset"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest identifies a file and its chunks so peers can verify pieces.
type Manifest struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Size      int64   `json:"size"`
	ChunkSize int     `json:"chunkSize"`
	SHA256    string  `json:"sha256"`
	Chunks    []Chunk `json:"chunks"`
}

// BuildManifest reads path and returns its manifest with per-chunk hashes.
func BuildManifest(path string, chunkSize int) (*Manifest, error) {
	if chunkSize <= 0 {
		chunkSize = 4 << 20
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	m := &Manifest{Name: filepath.Base(path), Size: info.Size(), ChunkSize: chunkSize}
	whole := sha256.New()
	buf := make([]byte, chunkSize)
	var offset int64
	index := 0
	for {
		n, err := io.ReadFull(f, buf)
		if err == io.EOF {
			break
		}
		if err != nil && err != io.ErrUnexpectedEOF {
			return nil, err
		}
		data := buf[:n]
		whole.Write(data)
		h := sha256.Sum256(data)
		m.Chunks = append(m.Chunks, Chunk{Index: index, Offset: offset, Size: n, SHA256: hex.EncodeToString(h[:])})
		offset += int64(n)
		index++
		if err == io.ErrUnexpectedEOF {
			break
		}
	}
	m.SHA256 = hex.EncodeToString(whole.Sum(nil))
	if m.ID == "" {
		m.ID = m.SHA256[:16]
	}
	return m, nil
}

// Handler serves a manifest and its chunks:
// GET {prefix}/manifest, GET {prefix}/chunk/{index}.
func Handler(m *Manifest, path string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/chunk/", func(w http.ResponseWriter, r *http.Request) {
		idxs := strings.TrimPrefix(r.URL.Path, "/chunk/")
		idx, err := strconv.Atoi(idxs)
		if err != nil || idx < 0 || idx >= len(m.Chunks) {
			http.Error(w, "invalid chunk", http.StatusBadRequest)
			return
		}
		c := m.Chunks[idx]
		f, err := os.Open(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		buf := make([]byte, c.Size)
		if _, err := f.ReadAt(buf, c.Offset); err != nil && err != io.EOF {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(buf)
	})
	return mux
}

// FetchOptions configures a peer download.
type FetchOptions struct {
	Seeds       []string // base URLs, e.g. http://peer:8080/p2p/<id>
	OutPath     string
	Concurrency int
	OnProgress  func(done, total int64)
}

type fetchedChunk struct {
	chunk Chunk
	data  []byte
}

// Fetch downloads all chunks from the available seeds, verifies chunk and file
// hashes, then atomically writes OutPath.
func Fetch(ctx context.Context, opt FetchOptions) (*Manifest, error) {
	if len(opt.Seeds) == 0 {
		return nil, errors.New("至少需要一个种子地址")
	}
	if opt.OutPath == "" {
		return nil, errors.New("OutPath 必填")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	var m *Manifest
	var lastErr error
	for _, seed := range opt.Seeds {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(seed, "/")+"/manifest", nil)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		var cand Manifest
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&cand)
		resp.Body.Close()
		if err == nil && len(cand.Chunks) >= 0 && cand.Size >= 0 {
			m = &cand
			break
		}
		lastErr = err
	}
	if m == nil {
		if lastErr == nil {
			lastErr = errors.New("没有可用种子")
		}
		return nil, fmt.Errorf("获取 manifest 失败: %w", lastErr)
	}
	if m.Size == 0 || len(m.Chunks) == 0 {
		// Empty file: just write it after hash check.
		empty := sha256.Sum256(nil)
		if hex.EncodeToString(empty[:]) != m.SHA256 {
			return nil, errors.New("空文件哈希不匹配")
		}
		if err := os.MkdirAll(filepath.Dir(opt.OutPath), 0o755); err != nil {
			return nil, err
		}
		return m, os.WriteFile(opt.OutPath, nil, 0o644)
	}
	workers := opt.Concurrency
	if workers <= 0 {
		workers = 4
	}
	indexes := make(chan int, len(m.Chunks))
	for i := range m.Chunks {
		indexes <- i
	}
	close(indexes)
	results := make(chan fetchedChunk, len(m.Chunks))
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	var startOnce sync.Once
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			seedOffset := worker
			for idx := range indexes {
				data, err := fetchChunk(ctx, client, opt.Seeds, seedOffset, m.Chunks[idx])
				if err != nil {
					select {
					case errs <- err:
					default:
					}
					return
				}
				results <- fetchedChunk{chunk: m.Chunks[idx], data: data}
			}
		}(w)
	}
	go func() { wg.Wait(); close(results) }()

	if err := os.MkdirAll(filepath.Dir(opt.OutPath), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(opt.OutPath), ".p2p-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	if err := tmp.Truncate(m.Size); err != nil {
		return nil, err
	}
	var done int64
	for fc := range results {
		if fc.chunk.Index < 0 || fc.chunk.Index >= len(m.Chunks) {
			continue
		}
		if _, err := tmp.WriteAt(fc.data, fc.chunk.Offset); err != nil {
			return nil, err
		}
		done += int64(len(fc.data))
		if opt.OnProgress != nil {
			startOnce.Do(func() {})
			opt.OnProgress(done, m.Size)
		}
	}
	select {
	case err := <-errs:
		return nil, err
	default:
	}
	// Verify whole file hash.
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, tmp); err != nil {
		return nil, err
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != m.SHA256 {
		return nil, fmt.Errorf("文件 SHA-256 校验失败: got %s want %s", sum, m.SHA256)
	}
	tmp.Close()
	if err := os.Rename(tmp.Name(), opt.OutPath); err != nil {
		return nil, err
	}
	return m, nil
}

func fetchChunk(ctx context.Context, client *http.Client, seeds []string, offset int, c Chunk) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < len(seeds)*2; attempt++ {
		seed := seeds[(offset+attempt)%len(seeds)]
		url := strings.TrimRight(seed, "/") + "/chunk/" + strconv.Itoa(c.Index)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			lastErr = fmt.Errorf("chunk %d from %s: status %d", c.Index, seed, resp.StatusCode)
			continue
		}
		if !VerifyChunk(c, data) {
			lastErr = fmt.Errorf("chunk %d hash mismatch from %s", c.Index, seed)
			continue
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no seed returned the chunk")
	}
	return nil, lastErr
}

// VerifyChunk checks a chunk payload against its manifest hash.
func VerifyChunk(c Chunk, data []byte) bool {
	if len(data) != c.Size {
		return false
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]) == c.SHA256
}
