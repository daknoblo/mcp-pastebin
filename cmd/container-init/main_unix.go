//go:build unix

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"syscall"
)

const appID = 65532

func prepare(dir string, uid, gid int) (result error) {
	info, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s: Symlinks als Datenverzeichnis sind nicht erlaubt", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, root.Close()) }()
	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) (result error) {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("%s/%s: nur reguläre Dateien und Verzeichnisse erlaubt", dir, path)
		}
		f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, f.Close()) }()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%s/%s: Dateibesitz konnte nicht geprüft werden", dir, path)
		}
		mode := fs.FileMode(0o700)
		if !info.IsDir() {
			if !info.Mode().IsRegular() || stat.Nlink != 1 {
				return fmt.Errorf("%s/%s: spezielle oder mehrfach verlinkte Datei wird abgelehnt", dir, path)
			}
			mode = 0o600
		}
		if int(stat.Uid) != uid || int(stat.Gid) != gid {
			if err := f.Chown(uid, gid); err != nil {
				return err
			}
		}
		if info.Mode()&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != mode {
			return f.Chmod(mode)
		}
		return nil
	})
}

func main() {
	if os.Geteuid() == 0 {
		probe := len(os.Args) == 2 && (os.Args[1] == "-healthcheck" || os.Args[1] == "-version")
		// Probes must not walk or change the live server's data directory.
		if !probe {
			// Same precedence as the app: MCP_PASTEBIN_DATA_DIR, then the legacy PASTER_ and TRANSFER_ names.
			dir := os.Getenv("MCP_PASTEBIN_DATA_DIR")
			if dir == "" {
				dir = os.Getenv("PASTER_DATA_DIR")
			}
			if dir == "" {
				dir = os.Getenv("TRANSFER_DATA_DIR")
			}
			if dir == "" {
				dir = "/appdata"
			}
			if err := prepare(dir, appID, appID); err != nil {
				log.Fatalf("Datenverzeichnis %s vorbereiten: %v", dir, err)
			}
		}
		if err := syscall.Setgroups(nil); err != nil {
			log.Fatal("Zusatzgruppen abgeben: ", err)
		}
		if err := syscall.Setgid(appID); err != nil {
			log.Fatal("Gruppenrechte abgeben: ", err)
		}
		if err := syscall.Setuid(appID); err != nil {
			log.Fatal("Root-Rechte abgeben: ", err)
		}
	}
	syscall.Umask(0o077)
	log.Fatal(syscall.Exec("/app/mcp-pastebin", append([]string{"/app/mcp-pastebin"}, os.Args[1:]...), os.Environ()))
}
