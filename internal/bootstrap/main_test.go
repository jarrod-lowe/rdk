package bootstrap

import (
	"os"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func TestMain(m *testing.M) { os.Exit(testkit.Main(m, []int{6}, nil)) }
