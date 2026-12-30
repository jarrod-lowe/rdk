package cmd

import (
	"os"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

func TestMain(m *testing.M) { os.Exit(testkit.Main(m, []int{4}, nil)) }
