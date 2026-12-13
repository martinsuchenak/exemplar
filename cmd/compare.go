package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/paularlott/cli"

	"github.com/martinsuchenak/exemplar/internal/anonymise"
	"github.com/martinsuchenak/exemplar/internal/app"
)

func init() {
	Register(compareDetectorsCmd())
}

// compareDetectorsCmd measures one detector against another (native against
// Presidio by default) on the user's own files: counts by default, the
// values only one found with --show. Nothing is stored; the text goes to
// Presidio, which every comparison asks (two different detectors always
// include presidio or combined), so the command says where first.
func compareDetectorsCmd() *cli.Command {
	return &cli.Command{
		Name:      "compare-detectors",
		Usage:     "Compare what two detectors (native and Presidio by default) find in files; the text goes to Presidio",
		Arguments: []cli.Argument{&cli.StringArg{Name: "file", Usage: "Files or directories", Required: true}},
		MaxArgs:   cli.UnlimitedArgs,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:       "presidio-url",
				Usage:      "Presidio Analyzer URL (or a service answering its API), for the detectors that ask it, e.g. http://localhost:3000",
				ConfigPath: []string{"anonymiser.presidio_url"},
				EnvVars:    []string{"PRESIDIO_URL"},
			},
			&cli.StringFlag{
				Name:       "anon-profiles-dir",
				Usage:      "Directory of extra anonymisation profiles (*.toml)",
				ConfigPath: []string{"anonymiser.profiles_dir"},
				EnvVars:    []string{"ANON_PROFILES_DIR"},
			},
			&cli.StringFlag{Name: "reference", Usage: "The detector to measure against: presidio (default), combined or native"},
			&cli.StringFlag{Name: "candidate", Usage: "The detector measured: native (default), combined or presidio"},
			&cli.StringFlag{Name: "profile", Usage: "Anonymisation profile (default: default)"},
			&cli.BoolFlag{Name: "json", Usage: "Print the comparison as JSON"},
			&cli.BoolFlag{Name: "show", Usage: "Print the values only one detector found to stderr (prints original data)"},
		},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			first, err := requireArg(cmd, "file")
			if err != nil {
				return err
			}
			args := append([]string{first}, cmd.GetArgs()...)
			for _, a := range args {
				if a == "-" {
					return errors.New("compare-detectors reads files, not stdin")
				}
			}
			paths, err := expandPaths(args)
			if err != nil {
				return err
			}
			files := make([]anonymise.File, 0, len(paths))
			seen := map[string]bool{}
			for _, p := range paths {
				// A file named twice ("dir dir/a.md") is compared once.
				if abs, err := filepath.Abs(p); err == nil {
					if seen[abs] {
						continue
					}
					seen[abs] = true
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return fmt.Errorf("reading %s: %w", p, err)
				}
				files = append(files, anonymise.File{Name: p, Data: data})
			}
			if u := cmd.GetString("presidio-url"); u != "" {
				// The URL may come from PRESIDIO_URL or the config file.
				_, _ = fmt.Fprintf(stderr, "exemplar: sending the files' text to Presidio at %s (from --presidio-url, PRESIDIO_URL or anonymiser.presidio_url).\n", presidioHost(u))
			}
			c, err := app.CompareDetectors(ctx, app.CompareConfig{
				ReferenceKind: cmd.GetString("reference"),
				CandidateKind: cmd.GetString("candidate"),
				PresidioURL:   cmd.GetString("presidio-url"),
				ProfilesDir:   cmd.GetString("anon-profiles-dir"),
				Profile:       cmd.GetString("profile"),
				Reference:     compareReference,
			}, files, cmd.GetBool("show"))
			if err != nil {
				return err
			}
			for _, f := range c.Failed {
				_, _ = fmt.Fprintf(stderr, "exemplar: skipped %s: %s\n", f.Name, f.Error)
			}
			if c.Files == 0 {
				return errors.New("no file could be read")
			}
			if cmd.GetBool("json") {
				err = writeComparisonJSON(stdout, c)
			} else {
				err = writeComparison(stdout, c)
			}
			if err != nil {
				return err
			}
			if cmd.GetBool("show") {
				writeComparisonValues(stderr, c)
			}
			return nil
		},
	}
}

// compareReference replaces Presidio in tests.
var compareReference anonymise.Detector

// writeComparison prints the comparison as a table.
func writeComparison(w io.Writer, c *anonymise.Comparison) error {
	_, _ = fmt.Fprintf(w, "Compared %s with %s on %d files (%d texts); values counted once per file.\n\n", c.Candidate, c.Reference, c.Files, c.Texts)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(tw, "ENTITY\tBOTH\t%s ONLY\t%s ONLY\tRECALL\t\n", strings.ToUpper(c.Reference), strings.ToUpper(c.Candidate))
	for _, e := range c.EntityNames() {
		ec := c.Entities[e]
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.2f\t\n", e, ec.Both, ec.ReferenceOnly, ec.CandidateOnly, ec.Recall())
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nRECALL is the share of %s's values %s found too. A value only %s found may be a name %s missed, or a word it took for one: --show lists them.\n",
		c.Reference, c.Candidate, c.Candidate, c.Reference)
	return err
}

// comparisonJSON is the comparison with each entity's recall.
type comparisonJSON struct {
	Reference string                  `json:"reference"`
	Candidate string                  `json:"candidate"`
	Files     int                     `json:"files"`
	Texts     int                     `json:"texts"`
	Entities  map[string]entityJSON   `json:"entities"`
	Failed    []anonymise.FileFailure `json:"failed,omitempty"`
}

type entityJSON struct {
	Both          int     `json:"both"`
	ReferenceOnly int     `json:"reference_only"`
	CandidateOnly int     `json:"candidate_only"`
	Recall        float64 `json:"recall"`
}

func writeComparisonJSON(w io.Writer, c *anonymise.Comparison) error {
	out := comparisonJSON{Reference: c.Reference, Candidate: c.Candidate, Files: c.Files, Texts: c.Texts, Entities: map[string]entityJSON{}, Failed: c.Failed}
	for e, ec := range c.Entities {
		out.Entities[e] = entityJSON{Both: ec.Both, ReferenceOnly: ec.ReferenceOnly, CandidateOnly: ec.CandidateOnly, Recall: ec.Recall()}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// writeComparisonValues prints the values only one detector found, which
// are original data, so it says so first.
func writeComparisonValues(w io.Writer, c *anonymise.Comparison) {
	_, _ = fmt.Fprintln(w, "The values below are ORIGINAL personal data: do not paste, share or keep them.")
	for _, e := range c.EntityNames() {
		ec := c.Entities[e]
		for _, v := range ec.ReferenceOnlyValues {
			_, _ = fmt.Fprintf(w, "  %-14s %s only  %s\n", e, c.Reference, v)
		}
		for _, v := range ec.CandidateOnlyValues {
			_, _ = fmt.Fprintf(w, "  %-14s %s only  %s\n", e, c.Candidate, v)
		}
	}
}
