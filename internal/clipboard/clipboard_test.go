package clipboard

import (
	"errors"
	"testing"
)

func TestCopyIsUnavailableOverSSH(t *testing.T) {
	for _, name := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "x")
			if err := Copy("text"); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Copy = %v, want ErrUnavailable", err)
			}
		})
	}
}
