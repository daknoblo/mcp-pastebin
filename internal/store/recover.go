package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// orphanDir holds blobs the database does not know. They may belong to a newer
	// database than the restored one, so they are kept for a while.
	orphanDir       = ".orphaned"
	OrphanRetention = 30 * 24 * time.Hour
)

func (s *Store) blobPath(elem ...string) string {
	return filepath.Join(append([]string{s.dir, "blobs"}, elem...)...)
}

// setAside moves a blob directory or a single chunk to the orphans instead of
// deleting it. The time stamp starts the retention period.
func (s *Store) setAside(path, name string) error {
	target := s.blobPath(orphanDir, name)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	if err := os.Rename(path, target); err != nil {
		return err
	}
	s.opened.Orphaned++
	now := time.Now()
	return os.Chtimes(target, now, now)
}

func (s *Store) purgeOrphans(now time.Time) error {
	items, err := os.ReadDir(s.blobPath(orphanDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, item := range items {
		info, err := item.Info()
		if err != nil {
			return err
		}
		if now.Sub(info.ModTime()) > OrphanRetention {
			if err := os.RemoveAll(s.blobPath(orphanDir, item.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// recoverBlobs compares the blobs with the database after a start. Temporary
// files of interrupted uploads go away, unknown blobs are set aside and files
// with missing chunks are marked, so that one lost blob never blocks the rest.
func (s *Store) recoverBlobs() error {
	files, deleted := map[string]File{}, map[string]bool{}
	for _, e := range s.entries {
		for _, f := range e.Files {
			if e.Deleted {
				deleted[f.ID] = true
			} else {
				files[f.ID] = f
			}
		}
	}
	dirs, err := os.ReadDir(s.blobPath())
	if err != nil {
		return err
	}
	missing := map[string]bool{}
	for id, f := range files {
		missing[id] = f.Chunks > 0
	}
	for _, dir := range dirs {
		id := dir.Name()
		f, known := files[id]
		switch {
		case id == orphanDir:
			continue
		case deleted[id]:
			if err := os.RemoveAll(s.blobPath(id)); err != nil {
				return err
			}
			continue
		case !known:
			if err := s.setAside(s.blobPath(id), id); err != nil {
				return err
			}
			continue
		}
		children, err := os.ReadDir(s.blobPath(id))
		if err != nil {
			return err
		}
		wanted := map[string]bool{}
		for n := range f.Chunks {
			wanted[filepath.Base(s.chunkPath(id, n))] = true
		}
		for _, child := range children {
			switch path := s.blobPath(id, child.Name()); {
			case wanted[child.Name()]:
				delete(wanted, child.Name())
			case strings.HasPrefix(child.Name(), ".pending-"):
				if err := os.Remove(path); err != nil {
					return err
				}
			default:
				if err := s.setAside(path, id+"-"+child.Name()); err != nil {
					return err
				}
			}
		}
		missing[id] = len(wanted) > 0
	}
	for id, e := range s.entries {
		if e.Deleted {
			continue
		}
		s.opened.Entries++
		e = clone(e)
		for i := range e.Files {
			f := &e.Files[i]
			s.opened.Files++
			if f.Damaged = missing[f.ID]; f.Damaged {
				s.opened.Damaged++
			}
			if err := os.MkdirAll(s.fileDir(f.ID), 0o700); err != nil {
				return err
			}
		}
		s.entries[id] = e
	}
	return nil
}
