// Package common holds small shared helpers for all OpenTCI services.
package common

import (
	"crypto/aes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Version is the OpenTCI release this tree implements.
const Version = "2.6.1"

// BuildVersion can be overridden at link time with -ldflags.
var BuildVersion = Version

// Envelope is the common JSON response shape. Console uses Code "000000" as
// success; the Go-style services use code 0. Use WriteOK / WriteErr helpers.
type Envelope struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// OK writes a console-style success envelope.
func OK(w http.ResponseWriter, data any) {
	WriteJSON(w, http.StatusOK, Envelope{Code: "000000", Message: "ok", Data: data})
}

// Fail writes a console-style error envelope.
func Fail(w http.ResponseWriter, status int, code string, err error) {
	msg := code
	if err != nil {
		msg = err.Error()
	}
	WriteJSON(w, status, Envelope{Code: code, Message: msg})
}

// OK0 writes a GoFrame-style success envelope (code 0).
func OK0(w http.ResponseWriter, data any) {
	WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": data})
}

// Fail0 writes a GoFrame-style error envelope.
func Fail0(w http.ResponseWriter, status int, code int, message string) {
	WriteJSON(w, status, map[string]any{"code": code, "message": message})
}

// Decode reads a JSON request body into a generic map. Empty bodies become an
// empty map. Numbers stay as float64.
func Decode(r *http.Request) (map[string]any, error) {
	out := map[string]any{}
	if r.Body == nil {
		return out, nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return out, nil
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// Str returns a string field from a map.
func Str(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		return fmt.Sprintf("%v", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// Int returns an int field from a map.
func Int(m map[string]any, key string, def int) int {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return int(i)
		}
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case string:
		var i int
		if _, err := fmt.Sscanf(t, "%d", &i); err == nil {
			return i
		}
	}
	return def
}

// IntOf is an alias for Int kept for call sites that read generic maps.
func IntOf(m map[string]any, key string, def int) int { return Int(m, key, def) }

// Bool returns a bool field from a map.
func Bool(m map[string]any, key string, def bool) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1" || t == "yes"
	case json.Number:
		i, _ := t.Int64()
		return i != 0
	case float64:
		return t != 0
	}
	return def
}

// Map returns a nested map field, creating an empty one when absent.
func Map(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok && v != nil {
		return v
	}
	return map[string]any{}
}

// Slice returns a slice field, or nil.
func Slice(m map[string]any, key string) []any {
	if v, ok := m[key].([]any); ok {
		return v
	}
	return nil
}

// RandomID returns n random bytes hex encoded.
func RandomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is unrecoverable for identifiers.
		panic(err)
	}
	return hex.EncodeToString(b)
}

// UUID returns a random RFC 4122 v4 UUID string.
func UUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// HashPassword produces a salted SHA-256 password record.
func HashPassword(pw string) string {
	salt := RandomID(16)
	sum := sha256.Sum256([]byte(salt + ":" + pw))
	return "sha256$" + salt + "$" + hex.EncodeToString(sum[:])
}

// CheckPassword verifies a password against HashPassword output. Legacy plain
// stored values are accepted so imported databases keep working.
func CheckPassword(stored, pw string) bool {
	if strings.HasPrefix(stored, "sha256$") {
		parts := strings.Split(stored, "$")
		if len(parts) != 3 {
			return false
		}
		sum := sha256.Sum256([]byte(parts[1] + ":" + pw))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(parts[2])) == 1
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(pw)) == 1
}

// SignSalt is the fixed trailing salt of the signed source string.
const SignSalt = "pcdm"

// canonicalParams renders params as compact JSON with sorted keys ({} when
// empty or unparseable), matching the request signing input.
func canonicalParams(params any) string {
	var v any
	switch t := params.(type) {
	case nil:
		return "{}"
	case string:
		if strings.TrimSpace(t) == "" || json.Unmarshal([]byte(t), &v) != nil {
			return "{}"
		}
	default:
		b, err := json.Marshal(params)
		if err != nil || json.Unmarshal(b, &v) != nil {
			return "{}"
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// Sign computes the request signature: MD5 hex of method&params&timestamp&pcdm.
func Sign(key, method string, params any, timestamp int64) string {
	sum := md5.Sum([]byte(fmt.Sprintf("%s&%s&%d&%s", method, canonicalParams(params), timestamp, SignSalt)))
	return hex.EncodeToString(sum[:])
}

// VerifySign checks a command signature.
func VerifySign(key, method string, params any, timestamp int64, sign string) bool {
	return hmac.Equal([]byte(Sign(key, method, params, timestamp)), []byte(strings.ToLower(sign)))
}

// SuperConnectKey is the shared AES-256 key of the super_connect channel.
const SuperConnectKey = "115a586d194b437ca8fe7adbe518bc73"

func aesECBEncrypt(key []byte, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := append(append([]byte(nil), plain...), bytesRepeat(byte(pad), pad)...)
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return out, nil
}

func aesECBDecrypt(key []byte, ct []byte) ([]byte, error) {
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return nil, errors.New("invalid ciphertext length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(ct))
	for i := 0; i < len(ct); i += aes.BlockSize {
		block.Decrypt(out[i:i+aes.BlockSize], ct[i:i+aes.BlockSize])
	}
	pad := int(out[len(out)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(out) {
		return nil, errors.New("invalid padding")
	}
	return out[:len(out)-pad], nil
}

func bytesRepeat(b byte, n int) []byte { return []byte(strings.Repeat(string([]byte{b}), n)) }

// EncryptPayload AES-256-ECB (PKCS#7) encrypts plain and base64-encodes it.
func EncryptPayload(key, plain string) (string, error) {
	ct, err := aesECBEncrypt([]byte(key), []byte(plain))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ct), nil
}

// DecryptPayload reverses EncryptPayload.
func DecryptPayload(key, b64 string) (string, error) {
	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", err
	}
	pt, err := aesECBDecrypt([]byte(key), ct)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// AtomicWriteFile writes data via a temp file in the same directory and rename.
func AtomicWriteFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// LocalIPs lists non-loopback IPv4 addresses.
func LocalIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ip, _, err := net.ParseCIDR(a.String())
			if err != nil || ip.To4() == nil {
				continue
			}
			out = append(out, ip.String())
		}
	}
	return out
}

// LocalMACs lists hardware addresses of physical-looking interfaces.
func LocalMACs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || len(iface.HardwareAddr) == 0 {
			continue
		}
		out = append(out, strings.ToUpper(iface.HardwareAddr.String()))
	}
	return out
}

// FirstNonEmpty returns the first non-empty string.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// Env returns the environment variable or a default.
func Env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// PathExists reports whether a path exists.
func PathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Now returns RFC3339 UTC time.
func Now() string { return time.Now().UTC().Format(time.RFC3339) }

// ErrNotFound is a sentinel used by stores and handlers.
var ErrNotFound = errors.New("not found")
