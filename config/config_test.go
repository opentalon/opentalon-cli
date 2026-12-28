package config

import "testing"

func TestDefaultDenyPatterns(t *testing.T) {
	s, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	denied := func(cmd string) bool {
		for _, re := range s.Deny {
			if re.MatchString(cmd) {
				return true
			}
		}
		return false
	}
	for _, cmd := range []string{"sudo ls", "rm -rf /", "rm -rf ~", "rm -fr ~/", "cd x && rm -Rf $HOME", "mkfs.ext4 /dev/sda", "dd if=x of=/dev/disk2", ":(){ :|:& };:", "shutdown -h now"} {
		if !denied(cmd) {
			t.Errorf("%q should be denied", cmd)
		}
	}
	for _, cmd := range []string{"rm -rf ./build", "rm -rf /tmp/x", "rm -rf ~/opentalon-work/out", "ls -la /", "python report.py"} {
		if denied(cmd) {
			t.Errorf("%q should be allowed", cmd)
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	s, err := Load(`{"workdir":"/w","default_timeout":"1h","max_timeout":"10m","deny_patterns":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	if s.DefaultTimeout != s.MaxTimeout || len(s.Deny) != 0 || s.Python.Venv != "/w/.venv" || s.OutputDir != "/w/.opentalon-cli/output" {
		t.Fatalf("settings: %+v", s)
	}
}
