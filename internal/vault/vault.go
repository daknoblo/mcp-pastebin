package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"
)

const frameSize = 1 << 20

var streamMagic = []byte("TRS1")

type Vault struct {
	key  []byte
	aead cipher.AEAD
}

type header struct {
	Version int    `json:"version"`
	Salt    []byte `json:"salt"`
	Check   []byte `json:"check"`
}

// Open never creates a new key over an existing store with a missing header.
func Open(dir, passphrase string) (*Vault, error) {
	if passphrase == "" {
		return nil, errors.New("Passphrase fehlt")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "vault.json")
	b, err := os.ReadFile(path)
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return nil, err
	}
	var h header
	if fresh {
		items, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.Name() != ".lock" {
				return nil, errors.New("Verschlüsselungs-Header fehlt in einem nicht leeren Datenverzeichnis; Sicherung wiederherstellen")
			}
		}
		h.Version = 1
		h.Salt = make([]byte, 32)
		if _, err := rand.Read(h.Salt); err != nil {
			return nil, err
		}
	} else if err := json.Unmarshal(b, &h); err != nil {
		return nil, fmt.Errorf("Verschlüsselungs-Header beschädigt: %w", err)
	}
	if h.Version != 1 || len(h.Salt) != 32 {
		return nil, errors.New("unbekannter oder beschädigter Verschlüsselungs-Header")
	}
	// Version 1 fixes the KDF parameters: Argon2id, 64 MiB, 3 passes, 4 lanes.
	key := argon2.IDKey([]byte(passphrase), h.Salt, 3, 64*1024, 4, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	v := &Vault{key: key, aead: aead}
	// "transfer:" labels and the transfer.db name are on-disk format: they predate the rename to mcp-pastebin and must not change.
	check := []byte("transfer: vault verification v1")
	if fresh {
		h.Check, err = v.Seal(check, "vault:verification:v1")
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(h)
		if err != nil {
			return nil, err
		}
		if err := AtomicWrite(path, func(w io.Writer) error {
			_, err := w.Write(b)
			return err
		}); err != nil {
			return nil, err
		}
	} else {
		got, err := v.Open(h.Check, "vault:verification:v1")
		if err != nil || !bytes.Equal(got, check) {
			return nil, errors.New("falsche Passphrase oder beschädigter Verifizierungs-Blob; Daten können nicht entschlüsselt werden")
		}
	}
	return v, nil
}

func (v *Vault) Seal(plain []byte, context string) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, plain, []byte(context)), nil
}

func (v *Vault) Open(sealed []byte, context string) ([]byte, error) {
	n := v.aead.NonceSize()
	if len(sealed) < n+v.aead.Overhead() {
		return nil, errors.New("verschlüsselte Daten sind unvollständig")
	}
	return v.aead.Open(nil, sealed[:n], sealed[n:], []byte(context))
}

func (v *Vault) streamAEAD(salt []byte) (cipher.AEAD, error) {
	mac := hmac.New(sha256.New, v.key)
	mac.Write([]byte("transfer:stream:v1:"))
	mac.Write(salt)
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// EncryptStream uses a fresh per-stream key and authenticates frame order,
// context and an obligatory final empty frame, using bounded frame buffers.
func (v *Vault) EncryptStream(w io.Writer, r io.Reader, context string) (int64, error) {
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return 0, err
	}
	aead, err := v.streamAEAD(salt)
	if err != nil {
		return 0, err
	}
	if err := writeAll(w, append(append([]byte{}, streamMagic...), salt...)); err != nil {
		return 0, err
	}
	buf := make([]byte, frameSize)
	var total int64
	var seq uint64
	for {
		n, readErr := io.ReadFull(r, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return total, readErr
		}
		if n > 0 {
			if err := writeFrame(w, aead, seq, buf[:n], context, false); err != nil {
				return total, err
			}
			total += int64(n)
			seq++
		}
		if readErr != nil {
			return total, writeFrame(w, aead, seq, nil, context, true)
		}
	}
}

func frameNonce(seq uint64) []byte {
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return nonce
}

func frameAAD(context string, final bool) []byte {
	flag := byte(0)
	if final {
		flag = 1
	}
	return append(append([]byte("transfer:frame:v1:"), []byte(context)...), flag)
}

func writeFrame(w io.Writer, aead cipher.AEAD, seq uint64, b []byte, context string, final bool) error {
	encrypted := aead.Seal(nil, frameNonce(seq), b, frameAAD(context, final))
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(encrypted)))
	if err := writeAll(w, length[:]); err != nil {
		return err
	}
	return writeAll(w, encrypted)
}

func writeAll(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

func (v *Vault) DecryptStream(w io.Writer, r io.Reader, context string) (int64, error) {
	header := make([]byte, 36)
	if _, err := io.ReadFull(r, header); err != nil {
		return 0, err
	}
	if !bytes.Equal(header[:4], streamMagic) {
		return 0, errors.New("unbekanntes Streamformat")
	}
	aead, err := v.streamAEAD(header[4:])
	if err != nil {
		return 0, err
	}
	var total int64
	buffer := make([]byte, frameSize+aead.Overhead())
	pending := make([]byte, 0, frameSize)
	for seq := uint64(0); ; seq++ {
		var size uint32
		if err := binary.Read(r, binary.BigEndian, &size); err != nil {
			return total, fmt.Errorf("Stream ohne authentifizierten Abschluss: %w", err)
		}
		if size < uint32(aead.Overhead()) || size > uint32(len(buffer)) {
			return total, errors.New("ungültige verschlüsselte Framegröße")
		}
		encrypted := buffer[:size]
		if _, err := io.ReadFull(r, encrypted); err != nil {
			return total, err
		}
		final := size == uint32(aead.Overhead())
		plain, err := aead.Open(encrypted[:0], frameNonce(seq), encrypted, frameAAD(context, final))
		if err != nil {
			return total, fmt.Errorf("Stream-Authentifizierung fehlgeschlagen: %w", err)
		}
		if final {
			var extra [1]byte
			if _, err := io.ReadFull(r, extra[:]); err != io.EOF {
				return total, errors.New("unerwartete Daten nach Streamabschluss")
			}
			if err := writeAll(w, pending); err != nil {
				return total, err
			}
			return total + int64(len(pending)), nil
		}
		// Withhold the last plaintext frame until its successor (or the final
		// marker) authenticates, so truncation cannot satisfy Content-Length.
		if err := writeAll(w, pending); err != nil {
			return total, err
		}
		total += int64(len(pending))
		pending = append(pending[:0], plain...)
	}
}

// AtomicWrite writes path through a temporary file next to it.
func AtomicWrite(path string, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := WriteSynced(f, write); err != nil {
		return err
	}
	return CommitFile(f.Name(), path)
}

// WriteSynced fills f, flushes it to disk and closes it in every case.
func WriteSynced(f *os.File, write func(io.Writer) error) error {
	err := write(f)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// CommitFile durably renames a finished temporary file to its final name.
func CommitFile(tmp, path string) error {
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
