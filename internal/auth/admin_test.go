package auth

import (
	"testing"

	"gciwog/internal/forge"
)

func TestIsAdmin(t *testing.T) {
	two := map[string]forge.Login{"github": nil, "forgejo": nil}
	one := map[string]forge.Login{"github": nil}
	for _, c := range []struct {
		name   string
		logins map[string]forge.Login
		admins []string
		forge  string
		login  string
		want   bool
	}{
		{"qualified, own forge", two, []string{"github:root"}, "github", "root", true},
		{"qualified, same login on another forge", two, []string{"github:root"}, "forgejo", "root", false},
		{"bare with two forges", two, []string{"root"}, "github", "root", false},
		{"bare with one forge", one, []string{"root"}, "github", "root", true},
		{"bare, other login", one, []string{"root"}, "github", "ana", false},
		{"qualified with one forge", one, []string{"github:root"}, "github", "root", true},
		{"both forges listed", two, []string{"github:root", "forgejo:root"}, "forgejo", "root", true},
	} {
		if got := New(c.logins, nil, c.admins, "").isAdmin(c.forge, c.login); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
