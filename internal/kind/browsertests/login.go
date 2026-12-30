package browsertests

import (
	"bytes"
	_ "embed"
	"path"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// The program that gets a token for the tests (login/main.go) is a Go module of its own in the
// project, so that a project with no Go code needs no go.mod for it, and one with some has nothing
// new in its own.

//go:embed login/main.go
var loginProgram []byte

const (
	// LoginDir is where the program is in rdk-managed/.
	LoginDir = "browser-login"
	// loginModule is the path of its module. Nothing can download it.
	loginModule = "rdk.invalid/browser-login"
	runtimeHere = "github.com/jarrod-lowe/rdk/internal/kind/deploytests/deploytest"
)

// loginDirect is what its code imports, and loginIndirect what that needs. go mod tidy makes the same
// of them, which a test checks.
var (
	loginDirect = []string{
		"github.com/aws/aws-sdk-go-v2",
		"github.com/aws/aws-sdk-go-v2/config",
	}
	loginIndirect = []string{
		"github.com/aws/aws-sdk-go-v2/credentials",
		"github.com/aws/aws-sdk-go-v2/feature/ec2/imds",
		"github.com/aws/aws-sdk-go-v2/internal/configsources",
		"github.com/aws/aws-sdk-go-v2/internal/endpoints/v2",
		"github.com/aws/aws-sdk-go-v2/internal/v4a",
		"github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding",
		"github.com/aws/aws-sdk-go-v2/service/internal/presigned-url",
		"github.com/aws/aws-sdk-go-v2/service/signin",
		"github.com/aws/aws-sdk-go-v2/service/sso",
		"github.com/aws/aws-sdk-go-v2/service/ssooidc",
		"github.com/aws/aws-sdk-go-v2/service/sts",
		"github.com/aws/smithy-go",
	}
)

func shareLogin(out emit.Emitter) error {
	files, err := deploytests.LoginFiles()
	if err != nil {
		return err
	}
	for name, content := range files {
		if err := out.Shared(path.Join(LoginDir, "deploytest", name), content); err != nil {
			return err
		}
	}
	goMod, goSum := ownmod.Module(loginModule, loginDirect, loginIndirect)
	for name, content := range map[string][]byte{
		"main.go": bytes.Replace(loginProgram, []byte(runtimeHere), []byte(loginModule+"/deploytest"), 1),
		"go.mod":  goMod,
		"go.sum":  goSum,
	} {
		if err := out.Shared(path.Join(LoginDir, name), content); err != nil {
			return err
		}
	}
	return nil
}
