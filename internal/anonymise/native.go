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
)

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
			return nil, fmt.Errorf("anonymiser.detector is %q but anonymiser.presidio_url is set: remove the URL, or set the detector to %q", DetectorNative, DetectorPresidio)
		}
		return Native{}, nil
	case DetectorPresidio:
		if presidioURL == "" {
			return nil, fmt.Errorf("anonymiser.detector %q needs anonymiser.presidio_url", DetectorPresidio)
		}
		return NewPresidio(presidioURL), nil
	default:
		return nil, fmt.Errorf("unknown anonymiser.detector %q: use %q or %q", kind, DetectorNative, DetectorPresidio)
	}
}

// DetectorName names a detector for the log: "native", "presidio", or its
// Go type for any other (a test's).
func DetectorName(d Detector) string {
	switch d.(type) {
	case Native, PatternsOnly:
		return DetectorNative
	case *Presidio:
		return DetectorPresidio
	case nil:
		return "none"
	default:
		return fmt.Sprintf("%T", d)
	}
}
