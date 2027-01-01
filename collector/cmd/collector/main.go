package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"homelab-os/collector/internal/compat"
	"homelab-os/collector/internal/observe"
	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

type config struct {
	Storage           storage.Config `json:"storage"`
	ExternalSpeedTest bool           `json:"externalSpeedTest"`
	Listen            string         `json:"listen"`
	Database          string         `json:"database"`
	ArchiveDir        string         `json:"archiveDir"`
	NamesFile         string         `json:"namesFile"`
	LocalCIDRs        []string       `json:"localCIDRs"`
	RetentionDays     int            `json:"retentionDays"`
	Sources           observe.Config `json:"sources"`
}

func main() {
	addr := flag.String("listen", "127.0.0.1:4181", "HTTP listen address")
	dbPath := flag.String("db", "/var/lib/homelab/traffic.sqlite", "SQLite database")
	archive := flag.String("archive-dir", "", "optional nlbwmon export directory")
	cidrFlag := flag.String("local-cidrs", "", "comma-separated local client networks")
	wan := flag.String("wan-interface", "", "WAN name for archive status comparison")
	file := flag.String("config", "", "site JSON")
	export := flag.String("export-preview", "", "export the latest validated snapshot and exit")
	job := flag.String("traffic-job", "", "one-shot snapshot or backup (no HTTP listener)")
	action := flag.String("storage-action", "", "one-shot Turso init, migrate, verify or restore")
	output := flag.String("storage-output", "", "new SQLite path for restore")
	flag.Parse()
	cfg := config{Listen: *addr, Database: *dbPath, ArchiveDir: *archive, LocalCIDRs: strings.Split(*cidrFlag, ","), RetentionDays: 90}
	cfg.Sources.Interfaces.WAN = *wan
	if *file != "" {
		body, err := os.ReadFile(*file)
		if err != nil {
			log.Fatal("cannot read config")
		}
		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.DisallowUnknownFields()
		if !json.Valid(body) || dec.Decode(&cfg) != nil {
			log.Fatal("invalid site config")
		}
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:4181"
	}
	if cfg.Database == "" {
		cfg.Database = "/var/lib/homelab/traffic.sqlite"
	}
	if cfg.RetentionDays == 0 {
		cfg.RetentionDays = 90
	}
	if err := cfg.Sources.Validate(); err != nil {
		log.Fatal(err)
	}
	if cfg.RetentionDays < 1 || cfg.RetentionDays > 366 {
		log.Fatal("invalid retention")
	}

	host, _, splitErr := net.SplitHostPort(cfg.Listen)
	if splitErr != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("collector must listen on a loopback address")
	}
	cidrs := []*net.IPNet{}
	for _, s := range cfg.LocalCIDRs {
		value := strings.TrimSpace(s)
		if value == "" {
			continue
		}
		_, n, e := net.ParseCIDR(value)
		if e != nil {
			log.Fatal("invalid local CIDR")
		}
		cidrs = append(cidrs, n)
	}
	if cfg.Sources.Gateway.Address != "" && len(cidrs) == 0 {
		log.Fatal("local CIDRs required for live capture")
	}
	if cfg.Storage.Driver == "turso" && cfg.ArchiveDir != "" {
		log.Fatal("Turso requires archiveDir to be empty")
	}
	store, err := cfg.Storage.Resolve(cfg.Database)
	if err != nil {
		log.Fatal(err)
	}
	maintenance := *action != "" || *output != ""
	lock, err := store.Lock(maintenance)
	if err != nil {
		log.Fatal(err)
	}
	defer lock.Close()
	if maintenance {
		if *job != "" || *file == "" || *export != "" || cfg.ArchiveDir != "" {
			log.Fatal("storage actions require a dedicated configuration without archive imports")
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		n, err := store.Maintain(ctx, *action, *output)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("storage %s complete: %d rows", *action, n)
		return
	}
	if *job != "" {
		if cfg.NamesFile != observe.TrafficNames(cfg.Database) || cfg.ArchiveDir != "" {
			log.Fatal("traffic jobs require private name map and completed archive migration")
		}
		if cfg.Sources.Gateway.Address == "" || *file == "" || *export != "" {
			log.Fatal("traffic job requires configured gateway")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := cfg.Sources.RunTrafficJob(ctx, *job, store, cidrs); err != nil {
			log.Fatal(err)
		}
		return
	}
	db, e := store.Open(context.Background())
	if e != nil {
		log.Fatal(e)
	}
	defer db.Close()
	var names traffic.Names
	if cfg.NamesFile != "" || cfg.ArchiveDir != "" {
		path := cfg.NamesFile
		if path == "" {
			path = filepath.Join(cfg.ArchiveDir, "hostnames.json")
		}
		names, e = traffic.LoadNames(path)
		if e != nil && (!os.IsNotExist(e) || cfg.NamesFile != "" && cfg.NamesFile != observe.TrafficNames(cfg.Database)) {
			log.Fatal("invalid name map")
		}
	}
	if cfg.ArchiveDir != "" {
		if len(cidrs) == 0 {
			log.Fatal("local CIDRs required when importing archives")
		}
		if e = traffic.ImportDir(db, cfg.ArchiveDir, cidrs, cfg.Sources.Interfaces.WAN); e != nil {
			log.Fatal(e)
		}
	}
	if *export != "" {
		date, err := traffic.LatestDate(context.Background(), db)
		if err != nil || date == "" {
			log.Fatal("missing snapshot")
		}
		v, err := traffic.ReadSnapshot(context.Background(), db, date, names)
		if err != nil {
			log.Fatal("snapshot unavailable")
		}
		body, err := json.Marshal(v)
		if err != nil || os.WriteFile(*export, body, 0600) != nil {
			log.Fatal("cannot export snapshot")
		}
		return
	}
	monitor := observe.NewMonitor(cfg.Sources, names)
	if cfg.Sources.Gateway.Address != "" {
		monitor.WANHistory = observe.NewWANHistory(db)
	}
	if cfg.Sources.OpenClash.URL != "" {
		monitor.Analytics, e = observe.NewAnalytics(db, store, cfg.Sources.OpenClash.CountryDB, cfg.RetentionDays)
		if e != nil {
			log.Print("proxy history unavailable")
		} else {
			defer monitor.Analytics.Close()
		}
	}
	reader, e := store.Reader()
	if e != nil {
		log.Fatal("cannot open history reader")
	}
	defer reader.Close()
	if cfg.Sources.Gateway.Address != "" {
		monitor.Journal = observe.NewJournal(db, reader, cfg.RetentionDays)
	}
	history := traffic.NewHistoryReader(reader)
	server := &http.Server{Addr: cfg.Listen, Handler: routesWithHistory(reader, monitor, cfg.ExternalSpeedTest, history), ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.NamesFile != "" {
		go monitor.WatchNames(ctx, cfg.NamesFile)
	}
	go history.Warm(ctx)
	go monitor.Run(ctx, db, cidrs, cfg.RetentionDays)
	go monitor.Analytics.Run(ctx)
	go monitor.RunIdleProxy(ctx)
	go monitor.Journal.Run(ctx)
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(c)
	}()
	log.Printf("collector listening on %s", cfg.Listen)
	if e = server.ListenAndServe(); e != nil && e != http.ErrServerClosed {
		log.Fatal(e)
	}
}
func routes(db *sql.DB, monitor *observe.Monitor, externalSpeedTest bool) http.Handler {
	return routesWithHistory(db, monitor, externalSpeedTest, traffic.NewHistoryReader(db))
}
func routesWithHistory(db *sql.DB, monitor *observe.Monitor, externalSpeedTest bool, history *traffic.HistoryReader) http.Handler {
	mux := http.NewServeMux()
	newSpeedTests(externalSpeedTest, monitor.Config).register(mux)
	registerPing(mux, monitor.Config.Echo)
	mux.HandleFunc("GET /api/v1/telemetry", func(w http.ResponseWriter, r *http.Request) {
		state := monitor.Read(r.Context())
		if r.URL.Query().Get("format") == "full" {
			history := r.URL.Query().Get("history")
			writeJSON(w, compat.Telemetry(state, monitor.Config, compat.Options{
				Compact: r.URL.Query().Get("compact") == "1",
				History: history == "1" || history == "long",
			}))
			return
		}
		// The older status view consumes only logical WAN history and proxy summary.
		state.PhysicalSeries = nil
		if state.Proxy != nil {
			proxy := *state.Proxy
			proxy.Proxies, proxy.Flows, proxy.Rates = nil, nil, nil
			state.Proxy = &proxy
		}
		if r.URL.Query().Get("history") != "long" && len(state.Series) > 60 {
			state.Series = state.Series[len(state.Series)-60:]
		}
		writeJSON(w, state)
	})
	mux.HandleFunc("GET /api/v1/auth/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"ok":            true,
			"authEnabled":   false,
			"authenticated": true,
			"method":        "lan",
		})
	})
	mux.HandleFunc("GET /api/v1/observe/overview", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if monitor.Config.LineMonitoring && r.URL.Query().Get("scope") == "wan" {
			writeJSON(w, compat.OverviewPings(monitor.Line(r.Context()), monitor.Config))
			return
		}
		writeJSON(w, compat.OverviewPings(monitor.Overview(r.Context()), monitor.Config))
	})
	mux.HandleFunc("GET /api/v1/radios", func(w http.ResponseWriter, r *http.Request) {
		ap := monitor.Radios(r.Context(), r.URL.Query().Get("refresh") == "1" && fullUIManualRequest(r))
		writeJSON(w, compat.Radios(ap))
	})
	historyRoutes(mux, monitor)
	mux.HandleFunc("GET /api/v1/analytics/traffic", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q := r.URL.Query()
		if !q.Has("client") && !q.Has("mac") && !q.Has("proxy") && !q.Has("scope") {
			if report, err := monitor.Analytics.Report(r.Context(), q.Get("window"), time.Now()); err == nil {
				writeJSON(w, report)
				return
			}
		}
		writeJSON(w, map[string]any{
			"ok":    false,
			"error": "traffic attribution unavailable",
		})
	})
	mux.HandleFunc("GET /api/v1/clients/throughput", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		value, err := traffic.ReadClientThroughput(
			r.Context(), db,
			r.URL.Query().Get("mac"), r.URL.Query().Get("ip"),
			r.URL.Query().Get("window"), time.Now(),
		)
		switch {
		case errors.Is(err, traffic.ErrRange):
			http.Error(w, "invalid or unsupported window", http.StatusBadRequest)
		case errors.Is(err, traffic.ErrNoClientSamples):
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no persisted client samples"})
		case err != nil:
			http.Error(w, "client history unavailable", http.StatusServiceUnavailable)
		default:
			writeJSON(w, value)
		}
	})
	mux.HandleFunc("GET /api/v1/traffic/samples", func(w http.ResponseWriter, r *http.Request) {
		end := time.Now().Unix()
		if raw := r.URL.Query().Get("end"); raw != "" {
			end, _ = strconv.ParseInt(raw, 10, 64)
		}
		minutes := 60
		if raw := r.URL.Query().Get("minutes"); raw != "" {
			minutes, _ = strconv.Atoi(raw)
		}
		if end <= 0 || minutes < 5 || minutes > 1440 {
			http.Error(w, "invalid range", 400)
			return
		}
		data, err := traffic.ReadSamples(r.Context(), db, end-int64(minutes)*60, end, monitor.Names())
		if err != nil {
			http.Error(w, "samples unavailable", 500)
			return
		}
		writeJSON(w, data)
	})
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if db.PingContext(r.Context()) != nil {
			http.Error(w, "database unavailable", 503)
			return
		}
		sources, ok := monitor.SourceHealth(time.Now())
		status := http.StatusOK
		if !ok {
			status = http.StatusServiceUnavailable
		}
		writeJSONStatus(w, status, map[string]any{"ok": ok, "service": "homelab", "mode": "live", "sources": sources})
	})
	mux.HandleFunc("GET /api/v1/traffic/current", func(w http.ResponseWriter, r *http.Request) {
		date, e := traffic.LatestDate(r.Context(), db)
		if e != nil {
			http.Error(w, "database unavailable", 500)
			return
		}
		if date == "" {
			http.Error(w, "no validated traffic snapshot", 503)
			return
		}
		v, e := traffic.ReadSnapshot(r.Context(), db, date, monitor.Names())
		if e != nil {
			http.Error(w, "snapshot unavailable", 500)
			return
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("GET /api/v1/traffic/{date}", func(w http.ResponseWriter, r *http.Request) {
		date := r.PathValue("date")
		if _, e := time.Parse("2006-01-02", date); e != nil {
			http.Error(w, "invalid date", http.StatusBadRequest)
			return
		}
		v, e := traffic.ReadSnapshot(r.Context(), db, date, monitor.Names())
		if errors.Is(e, traffic.ErrSnapshotNotFound) {
			http.Error(w, "snapshot not found", http.StatusNotFound)
			return
		}
		if e != nil {
			http.Error(w, "snapshot unavailable", http.StatusInternalServerError)
			return
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("GET /api/v1/traffic/days", func(w http.ResponseWriter, r *http.Request) {
		dates, e := traffic.ListDates(r.Context(), db)
		if e != nil {
			http.Error(w, "database unavailable", 500)
			return
		}
		writeJSON(w, map[string]any{"dates": dates})
	})
	mux.HandleFunc("GET /api/v1/traffic/history", func(w http.ResponseWriter, r *http.Request) {
		end := r.URL.Query().Get("end")
		if end == "" {
			var err error
			end, err = traffic.LatestHistoryDate(r.Context(), db)
			if err != nil {
				http.Error(w, "database unavailable", 500)
				return
			}
		}
		if end == "" {
			http.Error(w, "no validated traffic snapshots", 503)
			return
		}
		start := r.URL.Query().Get("start")
		if start == "" {
			days := 30
			if raw := r.URL.Query().Get("days"); raw != "" {
				parsed, err := strconv.Atoi(raw)
				if err != nil {
					http.Error(w, "invalid history range", 400)
					return
				}
				days = parsed
			}
			var err error
			start, err = traffic.HistoryRange(end, days)
			if err != nil {
				http.Error(w, "invalid history range", 400)
				return
			}
		}
		value, err := history.Read(r.Context(), start, end, monitor.Names())
		if errors.Is(err, traffic.ErrRange) {
			http.Error(w, "invalid history range", 400)
			return
		}
		if err != nil {
			http.Error(w, "history unavailable", 500)
			return
		}
		writeJSON(w, value)
	})
	return headers(mux)
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "cross-site request", 403)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}
