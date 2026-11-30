package monitor

import (
	"os"
	"testing"

	"github.com/abstractivemachines/perch/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
