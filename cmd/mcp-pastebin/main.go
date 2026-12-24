package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/mcpserver"
	"github.com/daknoblo/mcp-pastebin/internal/store"
	"github.com/daknoblo/mcp-pastebin/internal/version"
	"github.com/daknoblo/mcp-pastebin/internal/web"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "Lokalen HTTP-Server prüfen")
	showVersion := flag.Bool("version", false, "Version anzeigen")
	flag.Parse()
	if *showVersion {
		fmt.Printf("mcp-pastebin %s (%s, %s)\n", version.Display(), version.Commit, version.Date)
		return
	}
	if *healthcheck {
		if err := checkHealth(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("mcp-pastebin konnte nicht ausgeführt werden", "error", err)
		os.Exit(1)
	}
}

// gate admits requests until shutdown starts and lets shutdown wait for the
// handlers still running; SQLite must not close underneath them.
type gate struct {
	mu       sync.Mutex
	stopping bool
	requests sync.WaitGroup
}

func (g *gate) wrap(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		if g.stopping {
			g.mu.Unlock()
			http.Error(w, "Server wird beendet", http.StatusServiceUnavailable)
			return
		}
		g.requests.Add(1)
		g.mu.Unlock()
		defer g.requests.Done()
		handler.ServeHTTP(w, r)
	})
}

func (g *gate) stop() {
	g.mu.Lock()
	g.stopping = true
	g.mu.Unlock()
}

func run(log *slog.Logger) (result error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	s, err := store.Open(cfg.DataDir, cfg.Passphrase, cfg.MaxFileSize)
	if err != nil {
		return err
	}
	cfg.Passphrase = ""
	logOpened(log, cfg.DataDir, s.Opened())
	defer func() {
		if err := s.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("Datenbank schließen: %w", err))
		} else {
			log.Info("mcp-pastebin beendet")
		}
	}()
	if err := s.Expire(time.Now()); err != nil {
		return err
	}
	// Nothing is uploading yet, so unfinished upload_file entries are leftovers of a previous run.
	if n, err := s.SweepPending(); err != nil {
		return err
	} else if n > 0 {
		log.Info("Unvollständige Datei-Uploads gelöscht", "count", n)
	}
	for _, name := range config.ObsoleteEnv() {
		log.Warn("Einstellung wird ignoriert, die Funktion wurde entfernt", "name", name)
	}
	used, shadowed := config.LegacyEnv()
	for _, name := range used {
		log.Warn("Bisherige PASTER_/TRANSFER_-Einstellung wird weiter unterstützt; bitte auf MCP_PASTEBIN_ umstellen", "name", name)
	}
	for _, name := range shadowed {
		log.Warn("PASTER_/TRANSFER_-Einstellung wird ignoriert, weil eine Variante mit höherer Priorität gesetzt ist", "name", name)
	}
	webConfig := cfg
	webConfig.MCPToken = ""
	handler, err := web.New(s, webConfig, log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var background sync.WaitGroup
	background.Go(func() {
		s.Cleanup(ctx, cfg.CleanupInterval, func(err error) {
			log.Error("Abgelaufene Einträge löschen", "error", err)
		})
	})
	var admission gate
	servers := []*http.Server{{
		Addr: cfg.Addr, Handler: admission.wrap(handler), ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10,
	}}
	if cfg.MCPEnabled {
		mcpHandler := mcpserver.New(mcpserver.Options{Store: s, Config: cfg, Log: log})
		cfg.MCPToken = ""
		servers = append(servers, &http.Server{
			Addr: cfg.MCPAddr, Handler: admission.wrap(mcpHandler), ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10,
		})
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		admission.stop()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, server := range servers {
			if err := server.Shutdown(shutdown); err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					log.Warn("Laufende HTTP-Anfragen nach 5s abgebrochen; Uploads können fortgesetzt werden", "addr", server.Addr)
				} else {
					log.Error("HTTP-Server herunterfahren", "addr", server.Addr, "error", err)
				}
				if err := server.Close(); err != nil {
					log.Error("HTTP-Verbindungen schließen", "error", err)
				}
			}
		}
		// Close only interrupts sockets; handlers must finish before SQLite closes.
		admission.requests.Wait()
	}()
	log.Info("mcp-pastebin gestartet", "version", version.Display(), "addr", cfg.Addr)
	if cfg.MCPEnabled {
		log.Info("MCP aktiv", "addr", cfg.MCPAddr, "path", "/mcp", "readonly", cfg.MCPReadOnly)
	}
	results := make(chan error, len(servers))
	for _, server := range servers {
		go func() { results <- server.ListenAndServe() }()
	}
	var serveErr error
	for range servers {
		if err := <-results; !errors.Is(err, http.ErrServerClosed) {
			serveErr = errors.Join(serveErr, err)
		}
		stop()
	}
	<-shutdownDone
	background.Wait()
	return serveErr
}

// logOpened makes a wrong mount or an incomplete restore visible at once.
func logOpened(log *slog.Logger, dir string, found store.OpenReport) {
	if found.New {
		log.Warn("Neuer, leerer Datenbestand angelegt; bei einer bestehenden Installation sofort stoppen und Mount und Ordner prüfen", "dir", dir)
	}
	log.Info("Datenbestand geöffnet", "entries", found.Entries, "files", found.Files)
	if found.Orphaned > 0 {
		log.Warn("Dateien ohne Eintrag in der Datenbank beiseitegelegt (blobs/.orphaned); sie werden später gelöscht", "count", found.Orphaned, "days", int(store.OrphanRetention.Hours()/24))
	}
	if found.Damaged > 0 {
		log.Error("Beschädigte Dateien: verschlüsselte Teile fehlen; Sicherung wiederherstellen oder Dateien entfernen", "count", found.Damaged)
	}
}

func checkHealth() error {
	addr := config.ListenAddr()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://" + net.JoinHostPort(strings.Trim(host, "[]"), port) + "/healthz")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("Healthcheck: HTTP %d", response.StatusCode)
	}
	return nil
}
