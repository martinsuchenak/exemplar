// Package app opens the database and blob store and builds the services.
// Every entry point (serve, CLI commands, MCP tools) gets its services from
// here, so they all share the same access rules.
package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/paularlott/logger"

	"github.com/martinsuchenak/exemplar/build"
	"github.com/martinsuchenak/exemplar/internal/account"
	"github.com/martinsuchenak/exemplar/internal/anonymise"
	"github.com/martinsuchenak/exemplar/internal/audit"
	"github.com/martinsuchenak/exemplar/internal/backup"
	"github.com/martinsuchenak/exemplar/internal/blob"
	"github.com/martinsuchenak/exemplar/internal/dataset"
	"github.com/martinsuchenak/exemplar/internal/db"
	"github.com/martinsuchenak/exemplar/internal/exchange"
	"github.com/martinsuchenak/exemplar/internal/fixture"
	"github.com/martinsuchenak/exemplar/internal/generate"
	"github.com/martinsuchenak/exemplar/internal/ingest"
	"github.com/martinsuchenak/exemplar/internal/person"
	"github.com/martinsuchenak/exemplar/internal/recordschema"
	"github.com/martinsuchenak/exemplar/internal/runlimit"
	"github.com/martinsuchenak/exemplar/internal/scrub"
	"github.com/martinsuchenak/exemplar/internal/synth"
)

// Config locates an instance's data.
type Config struct {
	// DBPath is the SQLite database file.
	DBPath string
	// BlobDir holds fixture contents.
	BlobDir string
	// MaxFixtureBytes caps one fixture's content; 0 means no limit.
	MaxFixtureBytes int64
	// MaxIngestBytes caps one ingest request's input; 0 means no limit.
	MaxIngestBytes int64
	// MaxImportBytes caps one import archive; 0 means no limit.
	MaxImportBytes int64
	// MaxConcurrentRuns caps how many ingest and anonymise runs the
	// server holds at once, together, and separately how many record
	// generations; 0 means no limit.
	MaxConcurrentRuns int
	// AnonKey is the anonymisation secret; it enables ingest of real data,
	// and linked fakes in the anonymise tool.
	AnonKey []byte
	// Detector names the detector (anonymiser.detector): "native", the
	// default, "presidio", or "combined" (both). Empty picks Presidio when PresidioURL is set
	// (see anonymise.NewDetector).
	Detector string
	// PresidioURL is the Presidio Analyzer service, e.g.
	// http://localhost:3000.
	PresidioURL string
	// AnonDetector replaces the configured detector; tests use it.
	AnonDetector anonymise.Detector
	// NoMigrate opens an existing database without migrating it, and fails
	// unless its schema matches this build. For commands that run beside a
	// live server.
	NoMigrate bool
	// AnonProfilesDir holds extra anonymisation profiles (*.toml).
	AnonProfilesDir string
	// RecordSchemasDir holds extra record schemas (*.toml); a file named
	// like a built-in schema replaces it.
	RecordSchemasDir string
}

// App holds the services every entry point uses.
type App struct {
	conn     *db.Connection
	Audit    *audit.Service
	Accounts *account.Service
	Datasets *dataset.Service
	Fixtures *fixture.Service
	Persons  *person.Service
	Generate *generate.Service
	// RecordSchemas adds, changes and removes record schemas through the
	// API, and holds the set Generate uses.
	RecordSchemas *recordschema.Service
	Ingest        *ingest.Service
	// Scrub is the anonymise tool: files in, anonymised files out, nothing
	// stored.
	Scrub    *scrub.Service
	Exchange *exchange.Service
	// Backup is for host commands only; no API reaches it.
	Backup *backup.Service
}

// Open opens the database (running migrations) and blob store and builds the
// services. log may be nil.
func Open(ctx context.Context, log logger.Logger, cfg Config) (*App, error) {
	if cfg.DBPath == "" || cfg.BlobDir == "" {
		return nil, fmt.Errorf("database path and blob directory are required")
	}
	open := db.Open
	if cfg.NoMigrate {
		open = db.OpenCurrent
	}
	conn, err := open(ctx, log, cfg.DBPath)
	if err != nil {
		return nil, err
	}
	blobs, err := blob.NewStore(cfg.BlobDir, conn.DB.NewQueryBuilder())
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	auditService := audit.NewService(conn.DB)
	datasets := dataset.NewService(conn.DB, blobs, auditService)
	fixtures := fixture.NewService(conn.DB, blobs, datasets, auditService, cfg.MaxFixtureBytes)
	datasets.UseFixtures(fixtures)
	persons := person.NewService(conn.DB, auditService)
	schemas, replaced, err := synth.LoadSchemas(cfg.RecordSchemasDir)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("loading record schemas: %w", err)
	}
	if log != nil {
		for _, name := range replaced {
			log.Info("record schema file replaces the built-in one", "schema", name, "dir", cfg.RecordSchemasDir)
		}
	}
	recordSchemas := recordschema.NewService(conn.DB, auditService, schemas, log)
	if err := recordSchemas.Load(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	ingestCfg, scrubCfg, err := anonymiserConfig(cfg)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if log != nil {
		// Said at every start, so an upgrade that changes the detector (a
		// deployment that no longer passes a Presidio URL) shows in the log.
		log.Info("anonymiser", "detector", anonymise.DetectorName(scrubCfg.Detector), "ingest", ingestCfg != nil)
	}
	runs := runlimit.New(cfg.MaxConcurrentRuns)
	return &App{
		conn:     conn,
		Audit:    auditService,
		Accounts: account.NewService(conn.DB, auditService),
		Datasets: datasets,
		Fixtures: fixtures,
		Persons:  persons,
		// Record generations get a cap of their own, the same size: sharing
		// the anonymise runs' would leave generation busy for as long as a
		// long anonymise batch runs.
		Generate:      generate.NewService(conn.DB, datasets, fixtures, persons, auditService, recordSchemas, runlimit.New(cfg.MaxConcurrentRuns)),
		RecordSchemas: recordSchemas,
		Ingest:        ingest.NewService(conn.DB, datasets, fixtures, persons, auditService, ingestCfg, cfg.MaxIngestBytes, runs, log),
		Scrub:         scrub.NewService(conn.DB, persons, auditService, scrubCfg, cfg.MaxIngestBytes, runs, log),
		Exchange:      exchange.NewService(conn.DB, datasets, fixtures, persons, auditService, build.Version, cfg.MaxImportBytes),
		Backup:        backup.NewService(conn, blobs, auditService, cfg.DBPath, build.Version),
	}, nil
}

// anonymiserConfig builds the ingest setup, nil unless a key is configured
// (ingest then reports that it is not configured), and the anonymise tool's,
// which needs only the detector, always present: its fakes come from a key
// made for each run, and the server's key only for linked fakes.
func anonymiserConfig(cfg Config) (*ingest.Config, *scrub.Config, error) {
	profiles, err := anonymise.LoadProfiles(cfg.AnonProfilesDir)
	if err != nil {
		return nil, nil, fmt.Errorf("loading anonymisation profiles: %w", err)
	}
	var key anonymise.Key
	if len(cfg.AnonKey) > 0 {
		if key, err = anonymise.NewKey(cfg.AnonKey); err != nil {
			return nil, nil, err
		}
	}
	detector := cfg.AnonDetector
	if detector == nil {
		if detector, err = anonymise.NewDetector(cfg.Detector, cfg.PresidioURL); err != nil {
			return nil, nil, err
		}
	}
	scrubCfg := &scrub.Config{Detector: detector, Profiles: profiles, Key: key}
	if !key.Valid() {
		return nil, scrubCfg, nil
	}
	return &ingest.Config{Key: key, Detector: detector, Profiles: profiles}, scrubCfg, nil
}

// LocalConfig sets up the anonymise tool on its own, for the CLI's local
// mode.
type LocalConfig struct {
	// Key keeps fakes the same across runs; empty makes one per run.
	Key []byte
	// DetectorKind names the detector, as Config.Detector does.
	DetectorKind string
	// PresidioURL is the Presidio Analyzer service.
	PresidioURL string
	// PatternsOnly is the old name for DetectorKind "native", kept for
	// --patterns-only.
	PatternsOnly bool
	// Detector replaces the configured detector; tests use it.
	Detector anonymise.Detector
	// ProfilesDir holds extra anonymisation profiles (*.toml).
	ProfilesDir string
}

// LocalAnonymiser returns the anonymise tool without a database or server.
func LocalAnonymiser(cfg LocalConfig) (*scrub.Service, error) {
	kind := cfg.DetectorKind
	if cfg.PatternsOnly {
		if cfg.PresidioURL != "" {
			return nil, fmt.Errorf("give either a Presidio URL or patterns only, not both")
		}
		if kind != "" && kind != anonymise.DetectorNative {
			return nil, fmt.Errorf("--patterns-only is the native detector; it cannot be used with detector %q", kind)
		}
		kind = anonymise.DetectorNative
	}
	_, scrubCfg, err := anonymiserConfig(Config{AnonKey: cfg.Key, Detector: kind, PresidioURL: cfg.PresidioURL, AnonDetector: cfg.Detector, AnonProfilesDir: cfg.ProfilesDir})
	if err != nil {
		return nil, err
	}
	return scrub.NewLocal(scrubCfg), nil
}

// LocalGenerator returns record generation without a database or server,
// for the CLI's local mode: the built-in schemas plus every *.toml file in
// schemasDir (empty for none).
func LocalGenerator(schemasDir string) (*generate.Service, error) {
	schemas, _, err := synth.LoadSchemas(schemasDir)
	if err != nil {
		return nil, err
	}
	return generate.NewLocal(schemas), nil
}

// Checker returns the anonymise tool's check, which needs no database,
// key or detector.
func Checker() *scrub.Checker {
	return &scrub.Checker{}
}

// Close closes the database.
func (a *App) Close() error {
	return a.conn.Close()
}

// CompareConfig sets up a detector comparison, for the CLI's
// compare-detectors command: by default the native detector against
// Presidio.
type CompareConfig struct {
	// ReferenceKind and CandidateKind name the detectors as
	// anonymiser.detector does; empty is "presidio" and "native".
	ReferenceKind, CandidateKind string
	// PresidioURL is the Presidio Analyzer service (or one that answers
	// its API), for the kinds that ask it.
	PresidioURL string
	// ProfilesDir holds extra anonymisation profiles (*.toml).
	ProfilesDir string
	// Profile names the profile to compare with; empty is "default".
	Profile string
	// Reference and Candidate replace the detectors the kinds name; tests
	// use them.
	Reference, Candidate anonymise.Detector
}

// CompareDetectors compares what the native detector and Presidio find in
// files, on this machine, storing nothing. keepValues keeps the values only
// one of them found, which are original data.
func CompareDetectors(ctx context.Context, cfg CompareConfig, files []anonymise.File, keepValues bool) (*anonymise.Comparison, error) {
	profiles, err := anonymise.LoadProfiles(cfg.ProfilesDir)
	if err != nil {
		return nil, fmt.Errorf("loading anonymisation profiles: %w", err)
	}
	name := cfg.Profile
	if name == "" {
		name = "default"
	}
	profile := profiles[name]
	if profile == nil {
		return nil, fmt.Errorf("unknown profile %q (have: %s)", name, strings.Join(anonymise.ProfileNames(profiles), ", "))
	}
	refKind, candKind := cfg.ReferenceKind, cfg.CandidateKind
	if refKind == "" {
		refKind = anonymise.DetectorPresidio
	}
	if candKind == "" {
		candKind = anonymise.DetectorNative
	}
	if refKind == candKind {
		return nil, fmt.Errorf("comparing %q with itself: give --reference and --candidate different detectors", refKind)
	}
	detector := func(kind string, given anonymise.Detector) (anonymise.Detector, error) {
		if given != nil {
			return given, nil
		}
		url := cfg.PresidioURL
		if kind == anonymise.DetectorNative {
			url = "" // the URL is for the other detector
		}
		d, err := anonymise.NewDetector(kind, url)
		if err != nil {
			return nil, fmt.Errorf("%w (give --presidio-url for %q)", err, kind)
		}
		return d, nil
	}
	ref, err := detector(refKind, cfg.Reference)
	if err != nil {
		return nil, err
	}
	cand, err := detector(candKind, cfg.Candidate)
	if err != nil {
		return nil, err
	}
	return anonymise.CompareDetectors(ctx, ref, cand, profile, files, keepValues)
}
