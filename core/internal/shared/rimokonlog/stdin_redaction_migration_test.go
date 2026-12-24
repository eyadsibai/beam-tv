package rimokonlog

import "testing"

func TestStdinMigrationUnsupportedURLRedaction(t *testing.T) {
	sandbox(t)
	const want = "Unsupported URL: the link (oops)"
	if got := Redact("Unsupported URL: https://example.com/watch?v=dQw4w9WgXcQ&token=s3cret-t0ken (oops)"); got != want {
		t.Errorf("redacted unsupported-URL message did not match %q", want)
	}
}
