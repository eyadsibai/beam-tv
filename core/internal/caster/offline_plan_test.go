package caster

import "testing"

func TestOfflineProbeOutputIsBounded(t *testing.T) {
	var p probeOutput
	if n, err := p.Write(make([]byte, 1024*1024)); n != 1024*1024 || err != nil {
		t.Fatalf("exact limit: wrote %d, err %v", n, err)
	}
	if n, err := p.Write([]byte("x")); n != 0 || err == nil || p.buf.Len() != 1024*1024 {
		t.Fatalf("over limit: wrote %d, err %v, retained %d", n, err, p.buf.Len())
	}
}
