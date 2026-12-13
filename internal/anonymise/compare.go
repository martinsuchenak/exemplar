package anonymise

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/martinsuchenak/exemplar/internal/mimetree"
)

// Comparing two detectors on the same files: what each would have the
// engine replace. It measures the native detector against Presidio on a
// person's own data, so they can tell whether native finds enough for them
// before they stop running Presidio. Nothing is stored; the values found
// are kept only when the caller asks (they are original personal data).

// Comparison is what two detectors found in the same files, by entity.
type Comparison struct {
	// Reference and Candidate name the two detectors.
	Reference, Candidate string
	Files, Texts         int
	// Entities is keyed by entity type (PERSON, PHONE_NUMBER…).
	Entities map[string]*EntityComparison
	// Failed lists the files that could not be read, with why.
	Failed []FileFailure
}

// FileFailure is a file the comparison could not read.
type FileFailure struct {
	Name  string
	Error string
}

// EntityComparison counts, for one entity type, the distinct values per
// file both detectors found, and those only one did. A value is counted
// once per file, as the engine replaces it everywhere in a file.
type EntityComparison struct {
	Both, ReferenceOnly, CandidateOnly int
	// The values only one found, as file: value, when asked for. They are
	// original data.
	ReferenceOnlyValues, CandidateOnlyValues []string `json:",omitempty"`
}

// Recall is the share of the reference's values the candidate found too, or
// 1 when the reference found none.
func (c *EntityComparison) Recall() float64 {
	if c.Both+c.ReferenceOnly == 0 {
		return 1
	}
	return float64(c.Both) / float64(c.Both+c.ReferenceOnly)
}

// EntityNames returns the comparison's entity types, sorted.
func (c *Comparison) EntityNames() []string {
	out := make([]string, 0, len(c.Entities))
	for e := range c.Entities {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

// CompareDetectors runs every file's text, as the engine hands it to a
// detector (see compareText), through the engine's detection with each
// detector and the profile, and counts where they agree. A file that cannot
// be read is listed in Failed and skipped; a detector error stops the
// comparison, and says what Presidio answered only with keepValues, as the
// answer can quote the text. keepValues keeps the values only one detector
// found.
func CompareDetectors(ctx context.Context, reference, candidate Detector, p *Profile, files []File, keepValues bool) (*Comparison, error) {
	if p == nil {
		return nil, fmt.Errorf("no profile")
	}
	c := &Comparison{
		Reference: DetectorName(reference), Candidate: DetectorName(candidate),
		Entities: map[string]*EntityComparison{},
	}
	for _, file := range files {
		texts, err := compareText(ctx, file)
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if err != nil {
			c.Failed = append(c.Failed, FileFailure{Name: file.Name, Error: compareFileError(err, keepValues)})
			continue
		}
		ref, cand := newFound(p), newFound(p)
		for _, text := range texts {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := detectText(ctx, reference, p, nil, text, ref); err != nil {
				return nil, compareFailure(c.Reference, err, keepValues)
			}
			if err := detectText(ctx, candidate, p, nil, text, cand); err != nil {
				return nil, compareFailure(c.Candidate, err, keepValues)
			}
		}
		c.Files++
		c.Texts += len(texts)
		ref.dropFragments()
		cand.dropFragments()
		c.add(file.Name, ref.entities, cand.entities, keepValues)
	}
	return c, nil
}

// compareFileError says why a file could not be read. A charset error
// names the charset the file's sender wrote, which is the file's content,
// so it is named only with keepValues.
func compareFileError(err error, keepValues bool) string {
	if !keepValues && errors.Is(err, mimetree.ErrCharset) {
		return mimetree.ErrCharset.Error() + " (--show names it)"
	}
	return err.Error()
}

// add counts one file's values. Values match case aside, as the engine
// replaces them ("SARAH LANE" and "Sarah Lane" are one). A value both found
// counts as found by both even when they gave it different types; it is
// counted under the reference's.
func (c *Comparison) add(name string, ref, cand map[string]string, keepValues bool) {
	refs, cands := foldValues(ref), foldValues(cand)
	entity := func(e string) *EntityComparison {
		if c.Entities[e] == nil {
			c.Entities[e] = &EntityComparison{}
		}
		return c.Entities[e]
	}
	for k, v := range refs {
		if _, ok := cands[k]; ok {
			entity(v.entity).Both++
			continue
		}
		ec := entity(v.entity)
		ec.ReferenceOnly++
		if keepValues {
			ec.ReferenceOnlyValues = append(ec.ReferenceOnlyValues, name+": "+v.value)
		}
	}
	for k, v := range cands {
		if _, ok := refs[k]; ok {
			continue
		}
		ec := entity(v.entity)
		ec.CandidateOnly++
		if keepValues {
			ec.CandidateOnlyValues = append(ec.CandidateOnlyValues, name+": "+v.value)
		}
	}
	for _, ec := range c.Entities {
		sort.Strings(ec.ReferenceOnlyValues)
		sort.Strings(ec.CandidateOnlyValues)
	}
}

// foldedValue is one value found, under its lower case.
type foldedValue struct{ value, entity string }

// foldValues keys values by their lower case, keeping one spelling (the
// first in sorted order, so the output does not change from run to run)
// and its type.
func foldValues(values map[string]string) map[string]foldedValue {
	keys := make([]string, 0, len(values))
	for v := range values {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	out := make(map[string]foldedValue, len(values))
	for _, v := range keys {
		k := strings.ToLower(v)
		if _, ok := out[k]; !ok {
			out[k] = foldedValue{value: v, entity: values[v]}
		}
	}
	return out
}

// comparisonError is a detector failure in a comparison. Its message leaves
// out what Presidio said back unless the values are shown anyway; Unwrap
// still gives the whole error.
type comparisonError struct {
	msg string
	err error
}

func (e *comparisonError) Error() string { return e.msg }
func (e *comparisonError) Unwrap() error { return e.err }

func compareFailure(detector string, err error, show bool) error {
	if show {
		return fmt.Errorf("%s: %w", detector, err)
	}
	return &comparisonError{msg: fmt.Sprintf("%s: %s: %s", detector, ErrDetector, DetectorFailure(err)), err: err}
}

// compareText returns a file's texts as the engine hands them to a
// detector. For an email that is the headers that hold free text (Subject,
// List-Id without its id…), the text and HTML bodies (HTML as text), the
// preamble and epilogue, attached emails, and the text of attachments the
// anonymiser reads; address headers are left out, as the engine takes the
// people in them without a detector. Other files are read by ReadText.
func compareText(ctx context.Context, f File) ([]string, error) {
	def, err := findFormat(f.Name)
	if err != nil {
		return nil, err
	}
	if def.format != FormatEmail {
		return ReadText(ctx, f)
	}
	return compareEmailText(ctx, f.Data, 0)
}

func compareEmailText(ctx context.Context, data []byte, depth int) ([]string, error) {
	if depth > mimetree.MaxDepth {
		return nil, fmt.Errorf("attached emails nest more than %d levels deep", mimetree.MaxDepth)
	}
	root, err := mimetree.ParseAt(data, depth)
	if err != nil {
		return nil, err
	}
	var out []string
	add := func(t string) {
		if strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	var werr error
	root.Walk(func(p *mimetree.Part) {
		if werr != nil {
			return
		}
		for _, h := range p.Header.Fields {
			value := mimetree.DecodeHeader(h.Value)
			switch messageHeaderKinds[strings.ToLower(h.Name)] {
			case kindText:
				add(value)
			case kindListID:
				add(urlInAngles.ReplaceAllString(value, " "))
			}
		}
		if p.IsMultipart() {
			add(string(p.Preamble))
			add(string(p.Epilogue))
			return
		}
		mt, _ := p.MediaType()
		switch {
		case mt == "message/rfc822":
			b, err := p.Decoded()
			if err != nil {
				werr = err
				return
			}
			inner, err := compareEmailText(ctx, b, depth+1)
			if err != nil {
				werr = err
				return
			}
			out = append(out, inner...)
			return
		case reportTypes[mt]:
			return // the engine takes only the addresses in a report
		case isBodyText(p):
			t, err := p.Text()
			if err != nil {
				werr = err
				return
			}
			if mt == "text/html" {
				t = htmlText(t)
			}
			add(t)
			return
		}
		name := filename(p)
		if name == "" {
			if af, ok := attachmentFormats[mt]; ok {
				name = NameFor(af)
			}
		}
		adef, err := findFormat(name)
		if err != nil || adef.format == FormatEmail {
			return
		}
		b, err := p.Decoded()
		if err != nil {
			return
		}
		if inner, err := readText(ctx, adef.handler, File{Name: name, Data: b}, depth+1); err == nil {
			out = append(out, inner...)
		}
	})
	if werr != nil {
		return nil, werr
	}
	return out, nil
}
