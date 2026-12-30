package deploytest

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestATokenForAnotherProgram(t *testing.T) {
	pool, _ := loginable(t)
	data := os.Getenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER")
	token, err := Token(t.Context(), data, "tester", t.Logf)
	if err != nil || !pool.tokens[token] || len(pool.secrets) != 1 {
		t.Errorf("%q, %v, %d secrets", token, err, len(pool.secrets))
	}
	if want := []string{"AddUserPoolClientSecret", "token", "DeleteUserPoolClientSecret"}; !slices.Equal(pool.calls, want) {
		t.Errorf("it called %v", pool.calls)
	}
	for _, bad := range []string{"", "off", "{}", strings.Replace(data, "app", "", 1)} {
		if token, err := Token(t.Context(), bad, "tester", t.Logf); err == nil || token != "" || !strings.Contains(err.Error(), "how to log in as tester") {
			t.Errorf("%q: %q, %v", bad, token, err)
		}
	}
}

// Not even if the secret could not be deleted, when the token is there by then.
func TestATokenIsInNoError(t *testing.T) {
	pool, _ := loginable(t)
	pool.before = func(what string, _ int, w http.ResponseWriter) bool {
		if what != "DeleteUserPoolClientSecret" {
			return false
		}
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	token, err := Token(t.Context(), os.Getenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER"), "tester", t.Logf)
	if err == nil || token != "" || strings.Contains(err.Error(), "-value-") {
		t.Errorf("%q, %v", token, err)
	}
}

// Another project's pool lets in only the projects that it names, and nothing before this can tell.
func TestARefusalSaysWhatAnotherProjectHasToDo(t *testing.T) {
	pool, _ := loginable(t)
	pool.before = func(_ string, _ int, w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"__type":"AccessDeniedException"}`))
		return true
	}
	_, err := Token(t.Context(), os.Getenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER"), "tester", t.Logf)
	if err == nil || !strings.Contains(err.Error(), "AccessDeniedException") || !strings.Contains(err.Error(), "used_by_projects") {
		t.Errorf("%v", err)
	}
}
