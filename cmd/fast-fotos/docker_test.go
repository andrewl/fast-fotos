package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerOptionalModelInstallation(t *testing.T) {
	entrypoint, err := os.ReadFile("../../docker-entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, worldFlag, faceFlag, fail  string
		wantWorld, wantFace, wantWarning bool
	}{
		{name: "both enabled", wantWorld: true, wantFace: true},
		{name: "disabled", worldFlag: "false", faceFlag: "false"},
		{name: "world disabled", worldFlag: "false", wantFace: true},
		{name: "face disabled", faceFlag: "false", wantWorld: true},
		{name: "world failure is nonfatal", fail: "install-yolo-world.sh", wantWorld: true, wantFace: true, wantWarning: true},
		{name: "face failure is nonfatal", fail: "install-face-models.sh", wantWorld: true, wantFace: true, wantWarning: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.Mkdir(bin, 0755); err != nil {
				t.Fatal(err)
			}
			write := func(name, script string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			write("gosu", `shift; exec "$@"`)
			write("chown", `exit 0`)
			installer := `name="${0##*/}"; printf '%s\n' "$name" >> "$TEST_INSTALL_LOG"; [ "$name" != "$TEST_FAIL_INSTALLER" ]`
			write("install-yolo-world.sh", installer)
			write("install-face-models.sh", installer)
			write("fast-fotos", `printf 'app started\n'`)
			script := filepath.Join(dir, "entrypoint.sh")
			content := strings.ReplaceAll(string(entrypoint), "/usr/local/bin/", bin+"/")
			if err := os.WriteFile(script, []byte(content), 0755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "install.log")
			cmd := exec.Command("sh", script)
			cmd.Env = append(os.Environ(),
				"PATH="+bin+":"+os.Getenv("PATH"), "DATABASE_PATH=", "GEONAMES_DIR=", "OBJECT_MODEL_DIR=",
				"YOLO_WORLD_MODEL_DIR="+filepath.Join(dir, "world"), "FACE_MODEL_DIR="+filepath.Join(dir, "faces"),
				"YOLO_WORLD_AUTO_INSTALL="+tc.worldFlag, "FACE_AUTO_INSTALL="+tc.faceFlag,
				"TEST_INSTALL_LOG="+log, "TEST_FAIL_INSTALLER="+tc.fail)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "app started") {
				t.Fatalf("entrypoint failed: %v\n%s", err, output)
			}
			calls, err := os.ReadFile(log)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			for name, want := range map[string]bool{"install-yolo-world.sh": tc.wantWorld, "install-face-models.sh": tc.wantFace} {
				if got := strings.Contains(string(calls), name); got != want {
					t.Errorf("%s called = %v, want %v", name, got, want)
				}
			}
			if got := strings.Contains(string(output), "Warning:"); got != tc.wantWarning {
				t.Errorf("warning = %v, want %v; output %s", got, tc.wantWarning, output)
			}
		})
	}
}
