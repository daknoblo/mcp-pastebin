package store

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const backupPrefix = ".backup-"

func removeStaleBackups(dir string) error {
	stale, err := filepath.Glob(filepath.Join(dir, backupPrefix+"*"))
	if err != nil {
		return err
	}
	for _, path := range stale {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

// Backup writes a consistent tar of the data directory while the store stays in
// use: a database snapshot plus exactly the chunks it refers to. Everything in it
// is encrypted as on disk; restoring needs the same passphrase.
func (s *Store) Backup(w io.Writer) (result error) {
	snapshot, chunks, ids, err := s.snapshot()
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.Remove(snapshot), s.release(ids...)) }()
	archive := tar.NewWriter(w)
	if err := addToTar(archive, filepath.Join(s.dir, "vault.json"), "vault.json"); err != nil {
		return err
	}
	if err := addToTar(archive, snapshot, "transfer.db"); err != nil {
		return err
	}
	for _, path := range chunks {
		if err := addToTar(archive, filepath.Join(s.dir, path), filepath.ToSlash(path)); err != nil {
			return err
		}
	}
	return archive.Close()
}

// snapshot copies the database and acquires all files it lists. Committed chunks
// never change, so they can be read afterwards without the lock.
func (s *Store) snapshot() (path string, chunks, ids []string, err error) {
	id, err := NewID()
	if err != nil {
		return "", nil, nil, err
	}
	path = filepath.Join(s.dir, backupPrefix+id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return "", nil, nil, errors.Join(err, os.RemoveAll(path))
	}
	for _, e := range s.entries {
		if e.Deleted {
			continue
		}
		for _, f := range e.Files {
			ids = append(ids, f.ID)
			for n := range f.Chunks {
				chunk := filepath.Join("blobs", f.ID, filepath.Base(s.chunkPath(f.ID, n)))
				if f.Damaged {
					if _, err := os.Stat(filepath.Join(s.dir, chunk)); err != nil {
						continue
					}
				}
				chunks = append(chunks, chunk)
			}
		}
	}
	s.acquire(ids...)
	return path, chunks, ids, nil
}

func addToTar(archive *tar.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := archive.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: 0o600, ModTime: info.ModTime().Truncate(time.Second),
	}); err != nil {
		return err
	}
	_, err = io.Copy(archive, f)
	return err
}
