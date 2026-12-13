package anonymise

import (
	"context"
	"fmt"
)

// Detector kinds, as anonymiser.detector names them.
const (
	// DetectorNative is the built-in detector: no service to run.
	DetectorNative = "native"
	// DetectorPresidio asks a Presidio Analyzer service.
	DetectorPresidio = "presidio"
	// DetectorCombined runs the native detector and asks Presidio too,
	// taking what either finds.
	DetectorCombined = "combined"
)

// detectorKinds lists the kinds for error messages.
var detectorKinds = fmt.Sprintf("%q, %q or %q", DetectorNative, DetectorPresidio, DetectorCombined)

// Native is the built-in detector, which needs no service. The Go patterns
// (run on every text whatever the detector) find addresses, numbers and the
// rest; Native finds the people's names: those the engine already knows
// (from email headers, and column or key hints), wherever they appear, and
// those its name finder reads from the text itself (see names.go).
type Native struct{}

// Detect implements Detector. The threshold, a Presidio score, is not used.
func (Native) Detect(ctx context.Context, text string, names []string, threshold float64) ([]Span, error) {
	spans, err := PatternsOnly{}.Detect(ctx, text, names, threshold)
	if err != nil {
		return nil, err
	}
	return append(spans, nameSpans(text)...), nil
}

// Combined is the native detector with an external one on top: Presidio,
// or any service that answers Presidio's /analyze, such as Presidio with a
// transformer model or a wrapper around another model. The native
// detector's cues (titles, greetings, sign-offs, quoted headers) and lists
// are cheap and predictable; the external model finds the names in no list
// that only context gives away. A value either finds is replaced; where
// their spans overlap, the engine replaces both values (the longer first).
type Combined struct {
	External Detector
}

// Detect implements Detector: the native spans, then the external ones. An
// external failure fails the text, as with Presidio alone, so a text is
// never anonymised with less than was asked for.
func (c Combined) Detect(ctx context.Context, text string, names []string, threshold float64) ([]Span, error) {
	spans, err := Native{}.Detect(ctx, text, names, threshold)
	if err != nil {
		return nil, err
	}
	more, err := c.External.Detect(ctx, text, names, threshold)
	if err != nil {
		return nil, err
	}
	return append(spans, more...), nil
}

// NewDetector returns the detector anonymiser.detector names. An empty kind
// picks Presidio when presidioURL is set and the native detector otherwise,
// so a configuration written before the setting existed keeps working. A
// Presidio URL with the native detector is refused rather than ignored, so a
// server does not run on a detector its operator did not mean.
func NewDetector(kind, presidioURL string) (Detector, error) {
	switch kind {
	case "":
		if presidioURL != "" {
			return NewPresidio(presidioURL), nil
		}
		return Native{}, nil
	case DetectorNative:
		if presidioURL != "" {
			return nil, fmt.Errorf("anonymiser.detector is %q but anonymiser.presidio_url is set: remove the URL, or set the detector to %q or %q", DetectorNative, DetectorPresidio, DetectorCombined)
		}
		return Native{}, nil
	case DetectorPresidio, DetectorCombined:
		if presidioURL == "" {
			return nil, fmt.Errorf("anonymiser.detector %q needs anonymiser.presidio_url", kind)
		}
		if kind == DetectorCombined {
			return Combined{External: NewPresidio(presidioURL)}, nil
		}
		return NewPresidio(presidioURL), nil
	default:
		return nil, fmt.Errorf("unknown anonymiser.detector %q: use %s", kind, detectorKinds)
	}
}

// DetectorName names a detector for the log: "native", "presidio",
// "combined", or its Go type for any other (a test's).
func DetectorName(d Detector) string {
	switch d.(type) {
	case Native, PatternsOnly:
		return DetectorNative
	case *Presidio:
		return DetectorPresidio
	case Combined:
		return DetectorCombined
	case nil:
		return "none"
	default:
		return fmt.Sprintf("%T", d)
	}
}
