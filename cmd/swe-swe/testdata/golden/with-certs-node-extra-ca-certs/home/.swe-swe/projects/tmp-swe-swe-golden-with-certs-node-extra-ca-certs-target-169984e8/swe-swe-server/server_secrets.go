package main

// server_secrets.go -- keep the login password out of every process the server
// starts. Sessions run as the same Linux user as the server, so an inherited
// environment, or the server's own under /proc, would hand it to any agent.

import "os"

const passwordEnvKey = "SWE_SWE_PASSWORD"

// takenPassword is the password once takeServerSecrets removed it from the
// environment.
var takenPassword string

// takeServerSecrets moves the password out of the environment, so no child
// inherits it, and hides this process's /proc files from the user's other
// processes: /proc/<pid>/environ keeps the values the process started with.
// Call it before anything is spawned.
func takeServerSecrets() {
	takenPassword = os.Getenv(passwordEnvKey)
	os.Unsetenv(passwordEnvKey)
	hideOwnProcess()
}

// serverPassword is the login password, "" when login is off.
func serverPassword() string {
	if takenPassword != "" {
		return takenPassword
	}
	return os.Getenv(passwordEnvKey)
}
