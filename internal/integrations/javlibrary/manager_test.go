package javlibrary

import "testing"

func TestManagerReplacesAndClearsCookieWithoutRecreation(t *testing.T) {
	m, err := NewManager("")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.Configured() {
		t.Fatal("empty manager unexpectedly configured")
	}
	if err := m.Configure("userid=u1; session=s1"); err != nil {
		t.Fatal(err)
	}
	if !m.Configured() {
		t.Fatal("valid cookie not installed")
	}
	if err := m.Configure("userid=u2"); err == nil {
		t.Fatal("invalid cookie unexpectedly replaced active session")
	}
	if !m.Configured() {
		t.Fatal("invalid replacement discarded active session")
	}
	if err := m.Configure(""); err != nil {
		t.Fatal(err)
	}
	if m.Configured() {
		t.Fatal("cleared cookie remained configured")
	}
}
