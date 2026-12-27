package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

const testSecret = "hunter2-test-secret"

func TestSessionEnvHasNoPassword(t *testing.T) {
	t.Setenv(passwordEnvKey, testSecret)
	for _, mode := range []string{"chat", "terminal"} {
		if joined := strings.Join(buildSessionEnv(SessionEnvParams{SessionMode: mode}), "\n"); strings.Contains(joined, testSecret) {
			t.Errorf("%s session gets the password", mode)
		}
	}
}

// The test binary plays the server: it takes the secrets, starts a child, then
// waits so the test can look at it from outside like a session would.
func TestServerSecretsHelper(t *testing.T) {
	if os.Getenv("SWE_TEST_SECRETS_HELPER") != "1" {
		t.Skip("helper for TestTakeServerSecrets")
	}
	takeServerSecrets()
	child, err := exec.Command("env").Output()
	fmt.Printf("READY kept=%v childHasIt=%v err=%v\n",
		serverPassword() == testSecret, strings.Contains(string(child), testSecret), err)
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func TestTakeServerSecrets(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestServerSecretsHelper$")
	cmd.Env = append(os.Environ(), "SWE_TEST_SECRETS_HELPER=1", passwordEnvKey+"="+testSecret)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("helper: %v", err)
		}
	}()

	ready := ""
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if strings.HasPrefix(sc.Text(), "READY") {
			ready = sc.Text()
			break
		}
	}
	if ready != "READY kept=true childHasIt=false err=<nil>" {
		t.Fatalf("helper said %q", ready)
	}
	if runtime.GOOS != "linux" {
		return
	}
	if os.Getuid() == 0 {
		t.Skip("root can read every process")
	}
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", cmd.Process.Pid)); err == nil {
		t.Errorf("server environment is readable from outside (has password: %v)", strings.Contains(string(data), testSecret))
	}
}
