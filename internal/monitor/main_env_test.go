package monitor

import (
	"os"
	"testing"

	"github.com/abstractivemachines/treeline/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
