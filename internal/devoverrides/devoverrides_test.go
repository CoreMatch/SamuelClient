package devoverrides

import "testing"

func TestURLOnlyForDevelopmentChannel(t *testing.T) {
	t.Setenv("SC_TEST_ENDPOINT", "http://127.0.0.1:18080/")
	if got := URL("development", "SC_TEST_ENDPOINT", "https://prod.example"); got != "http://127.0.0.1:18080" {
		t.Fatalf("development override = %q", got)
	}
	if got := URL("release", "SC_TEST_ENDPOINT", "https://prod.example"); got != "https://prod.example" {
		t.Fatalf("release must ignore override, got %q", got)
	}
	t.Setenv("SC_TEST_ENDPOINT", "")
	if got := URL("development", "SC_TEST_ENDPOINT", "https://prod.example"); got != "https://prod.example" {
		t.Fatalf("missing override = %q", got)
	}
}
