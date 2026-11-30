package harness

import (
	"os/exec"
	"strings"
)

type PostgresServer struct {
	ConnStr string
}

func runCommandWithLogs(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stderr = makeLogStreamer("postgres", "stderr")
	cmd.Stdout = makeLogStreamer("postgres", "stdout")
	err := cmd.Start()
	if err != nil {
		panic("Error starting up postgres: " + err.Error())
	}
}

// postgresCluster returns the version and name of the Postgres cluster that
// the image's `postgresql` package created (for example "15" and "main"). The
// version depends on the Debian release, so it can't be hardcoded.
func postgresCluster() (string, string) {
	out, err := exec.Command("pg_lsclusters", "--no-header").Output()
	if err != nil {
		panic("Error listing postgres clusters: " + err.Error())
	}

	// Each line looks like: 15  main  5432 down postgres /var/lib/postgresql/15/main ...
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		panic("No postgres cluster found, pg_lsclusters printed: " + string(out))
	}

	return fields[0], fields[1]
}

func StartPostgresServer() *PostgresServer {
	version, name := postgresCluster()

	runCommandWithLogs(
		"pg_ctlcluster",
		version,
		name,
		"start",
	)

	waitTCP("127.0.0.1:5432")

	runCommandWithLogs(
		"runuser",
		"-u",
		"postgres",
		"--",
		"psql",
		"-c",
		"ALTER USER postgres WITH PASSWORD 'postgres';",
	)

	return &PostgresServer{
		ConnStr: "postgres://postgres:postgres@localhost/postgres",
	}
}

func (server *PostgresServer) Stop() {
	version, name := postgresCluster()

	runCommandWithLogs(
		"pg_ctlcluster",
		version,
		name,
		"stop",
	)
}
