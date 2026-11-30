package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/store"
)

const magic = "NX402BAK1"
const pbkdf2Iterations = 20_000

// Result is the public snapshot metadata. The raw backup key is never included.
type Result struct {
	SnapshotFile   string `json:"snapshotFile"`
	SizeBytes      int64  `json:"sizeBytes"`
	SHA256         string `json:"sha256"`
	Encrypted      bool   `json:"encrypted"`
	AuditChainHead string `json:"auditChainHead"`
	CreatedAt      string `json:"createdAt"`
}

// Snapshot copies a live SQLite database with VACUUM INTO and encrypts that file.
func Snapshot(db *store.DB, sourceLabel, destDir, passphrase, auditHead string) (Result, error) {
	if db == nil {
		return Result{}, fmt.Errorf("sqlite store is unset")
	}
	if strings.TrimSpace(passphrase) == "" {
		return Result{}, fmt.Errorf("NEXUS_BACKUP_KEY is unset")
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return Result{}, err
	}
	plainPath := filepath.Join(destDir, sourceLabel+".plain.db")
	if err := db.VacuumInto(plainPath); err != nil {
		return Result{}, err
	}
	defer os.Remove(plainPath)
	plain, err := os.ReadFile(plainPath)
	if err != nil {
		return Result{}, err
	}
	sum := sha256.Sum256(plain)
	blob, err := Encrypt(passphrase, plain, auditHead, hex.EncodeToString(sum[:]))
	if err != nil {
		return Result{}, err
	}
	name := fmt.Sprintf("%s-%s.nxbak", sourceLabel, time.Now().UTC().Format("20060102T150405.000000000Z"))
	path := filepath.Join(destDir, name)
	if err := os.WriteFile(path, blob, 0o600); err != nil {
		return Result{}, err
	}
	if err := retain(destDir, sourceLabel, 7); err != nil {
		return Result{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return Result{}, err
	}
	fileSum := sha256.Sum256(blob)
	head := auditHead
	if head != "" && !strings.HasPrefix(head, "0x") {
		head = "0x" + head
	}
	return Result{
		SnapshotFile: path, SizeBytes: info.Size(), SHA256: hex.EncodeToString(fileSum[:]),
		Encrypted: true, AuditChainHead: head, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

// Encrypt seals plaintext with AES-256-GCM. The header is authenticated but not secret.
func Encrypt(passphrase string, plaintext []byte, auditHead, plainSHA string) ([]byte, error) {
	salt := make([]byte, 16)
	nonce := make([]byte, 12)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	header, _ := json.Marshal(map[string]string{"auditChainHead": auditHead, "plainSha256": plainSHA, "v": "1"})
	key := pbkdf2([]byte(passphrase), salt, pbkdf2Iterations, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plaintext, header)
	out := append([]byte(magic), salt...)
	out = append(out, nonce...)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(header)))
	out = append(out, lenBuf[:]...)
	out = append(out, header...)
	return append(out, sealed...), nil
}

// Decrypt checks the authenticated header and returns the plaintext database.
func Decrypt(passphrase string, blob []byte) (plain []byte, auditHead, plainSHA string, err error) {
	if len(blob) < len(magic)+16+12+4 || string(blob[:len(magic)]) != magic {
		return nil, "", "", fmt.Errorf("snapshot header was not recognized")
	}
	pos := len(magic)
	salt := blob[pos : pos+16]
	pos += 16
	nonce := blob[pos : pos+12]
	pos += 12
	headerLen := int(binary.BigEndian.Uint32(blob[pos : pos+4]))
	pos += 4
	if headerLen < 0 || pos+headerLen > len(blob) {
		return nil, "", "", fmt.Errorf("snapshot header is truncated")
	}
	header := blob[pos : pos+headerLen]
	pos += headerLen
	key := pbkdf2([]byte(passphrase), salt, pbkdf2Iterations, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, "", "", err
	}
	plain, err = gcm.Open(nil, nonce, blob[pos:], header)
	if err != nil {
		return nil, "", "", fmt.Errorf("snapshot authentication failed")
	}
	var meta map[string]string
	_ = json.Unmarshal(header, &meta)
	sum := sha256.Sum256(plain)
	if meta["plainSha256"] != "" && meta["plainSha256"] != hex.EncodeToString(sum[:]) {
		return nil, "", "", fmt.Errorf("snapshot plaintext checksum does not match")
	}
	return plain, meta["auditChainHead"], meta["plainSha256"], nil
}

// Restore decrypts an archive into a staging file. When swap is set and the checks pass, it replaces dest.
func Restore(archive, passphrase, dest string, swap bool) error {
	blob, err := os.ReadFile(archive)
	if err != nil {
		return err
	}
	plain, _, _, err := Decrypt(passphrase, blob)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "nexus402-restore")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	staged := filepath.Join(dir, "restore.db")
	if err := os.WriteFile(staged, plain, 0o600); err != nil {
		return err
	}
	if err := integrity(staged); err != nil {
		return err
	}
	if err := verifyAudit(staged); err != nil {
		return err
	}
	if !swap {
		return nil
	}
	if strings.TrimSpace(dest) == "" {
		return fmt.Errorf("NEXUS_DB_PATH is unset, so the intact snapshot was not swapped")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil && filepath.Dir(dest) != "." {
		return err
	}
	incoming := dest + ".incoming"
	if err := os.WriteFile(incoming, plain, 0o600); err != nil {
		return err
	}
	if err := integrity(incoming); err != nil {
		_ = os.Remove(incoming)
		return err
	}
	backupCopy := dest + ".previous"
	_ = os.Remove(backupCopy)
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, backupCopy); err != nil {
			_ = os.Remove(incoming)
			return err
		}
	}
	if err := os.Rename(incoming, dest); err != nil {
		_ = os.Rename(backupCopy, dest)
		return err
	}
	return nil
}

// VerifyFile decrypts an archive, checks SQLite integrity, and walks the audit chain when rows exist.
func VerifyFile(path, passphrase string) error {
	return Restore(path, passphrase, "", false)
}

func integrity(path string) error {
	db, err := store.Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.List("audit")
	_ = rows
	if err != nil && !strings.Contains(err.Error(), "no such table") {
		return err
	}
	check, err := db.Integrity()
	if err != nil {
		return err
	}
	if check != "ok" {
		return fmt.Errorf("PRAGMA integrity_check == %s", check)
	}
	return nil
}

func verifyAudit(path string) error {
	db, err := store.Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.List("audit")
	if err != nil || len(rows) == 0 {
		return nil
	}
	result := audit.VerifyLines(rows)
	if !result.Intact {
		return fmt.Errorf("audit chain broke at sequence %d", result.BrokenAt)
	}
	return nil
}

func retain(dir, label string, keep int) error {
	matches, err := filepath.Glob(filepath.Join(dir, label+"-*.nxbak"))
	if err != nil {
		return err
	}
	sort.Strings(matches)
	if len(matches) <= keep {
		return nil
	}
	for _, path := range matches[:len(matches)-keep] {
		_ = os.Remove(path)
	}
	return nil
}

func pbkdf2(password, salt []byte, iterations, keyLen int) []byte {
	out := make([]byte, 0, keyLen)
	block := 1
	for len(out) < keyLen {
		mac := hmac.New(sha256.New, password)
		_, _ = mac.Write(salt)
		var counter [4]byte
		binary.BigEndian.PutUint32(counter[:], uint32(block))
		_, _ = mac.Write(counter[:])
		u := mac.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iterations; i++ {
			mac = hmac.New(sha256.New, password)
			_, _ = mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
		block++
	}
	return out[:keyLen]
}
