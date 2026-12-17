//go:build !darwin

package privacy

import (
	"context"
	"fmt"
	"os"

	"github.com/obutora/stagent/internal/wire"
)

// Status answers privacy.status: no service outside macOS.
func Status(context.Context, string, error, string, string) (wire.PrivacyStatusResult, error) {
	return wire.PrivacyStatusResult{Services: []wire.PrivacyService{}}, nil
}

// ProbeMain exists only on macOS, where Status starts it.
func ProbeMain([]string) int {
	fmt.Fprintln(os.Stderr, "stagent: privacy-probe is for macOS only")
	return 2
}
