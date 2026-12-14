package ctlkit

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Engine is the kind of a database server.
type Engine string

// The engines that Database can dump and load.
const (
	Postgres Engine = "postgres" // PostgreSQL
	MariaDB  Engine = "mariadb"
	MySQL    Engine = "mysql"
	MongoDB  Engine = "mongodb" // MongoDB 7 and 8
)

// Database is one database in a container of the project. The dump and
// the load run the tools of the database image inside the container, so
// the tool version always matches the server, and the host needs no
// database client.
type Database struct {
	Name      string // The name in the backup archive, for example "main"
	Engine    Engine
	Container string // The container name
	Database  string // The database. For MongoDB, "" means all databases.
	User      string
	// PasswordFile is the path of the password file in the container,
	// for example the target of a Secret= line. The password goes from
	// that file into the environment of the tool for PostgreSQL, and
	// into a temporary option file for the other engines, inside the
	// container. It is never an argument on the host.
	// Leave it empty if the server accepts the user on its local socket
	// without a password, as the PostgreSQL image does.
	PasswordFile string
	// ReplicaSet is true if the MongoDB server is a replica set. The
	// dump then includes the oplog, and is consistent at one moment.
	// It then covers all databases.
	ReplicaSet bool
}

var (
	dbIdent = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)
	dbPath  = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
)

// Check returns an error if a field of d is not valid.
func (d Database) Check() error {
	for field, v := range map[string]string{"name": d.Name, "container": d.Container, "user": d.User} {
		if !dbIdent.MatchString(v) {
			return fmt.Errorf("database %q: %s %q is not valid", d.Name, field, v)
		}
	}
	if d.Database != "" && !dbIdent.MatchString(d.Database) {
		return fmt.Errorf("database %q: database name %q is not valid", d.Name, d.Database)
	}
	if d.PasswordFile != "" && !dbPath.MatchString(d.PasswordFile) {
		return fmt.Errorf("database %q: password file %q is not valid", d.Name, d.PasswordFile)
	}
	switch d.Engine {
	case Postgres, MariaDB, MySQL:
		if d.Database == "" {
			return fmt.Errorf("database %q: the database name is necessary", d.Name)
		}
	case MongoDB:
		if d.ReplicaSet && d.Database != "" {
			return fmt.Errorf("database %q: a dump with the oplog covers all databases", d.Name)
		}
	default:
		return fmt.Errorf("database %q: unknown engine %q", d.Name, d.Engine)
	}
	return nil
}

// envScript puts the content of the file $2 into the environment
// variable $1 and starts the command in the other arguments. The values
// are arguments of the shell, not text in the script, so no value can
// change the script.
const envScript = `v="$(cat "$2")" && export "$1=$v" && shift 2 && exec "$@"`

// cnfScript writes the content of the file $1 as the password into an
// option file for the MariaDB and MySQL tools, starts the tool $2 with
// that file and the other arguments, and removes the file. The option
// --defaults-extra-file must be the first argument of the tool. The
// password must not contain a double quote or a backslash: a generated
// secret is hexadecimal text.
const cnfScript = `umask 077
f="$(mktemp)" || exit 1
trap 'rm -f "$f"' EXIT
printf '[client]\npassword="%s"\n' "$(cat "$1")" > "$f" || exit 1
tool="$2"
shift 2
"$tool" --defaults-extra-file="$f" "$@"`

// mongoScript writes the content of the file $1 as the password into a
// config file for the MongoDB tools, starts the command in the other
// arguments with that file, and removes the file. The MongoDB tools have
// no environment variable for the password. The password must not
// contain a single quote: a generated secret is hexadecimal text.
const mongoScript = `umask 077
f="$(mktemp)" || exit 1
trap 'rm -f "$f"' EXIT
printf "password: '%s'\n" "$(cat "$1")" > "$f" || exit 1
shift
"$@" --config "$f"`

// wrap returns the podman arguments that run tool in the container.
func (d Database) wrap(passwordEnv string, tool ...string) []string {
	args := []string{"exec", "-i", d.Container}
	switch {
	case d.PasswordFile == "":
		return append(args, tool...)
	case d.Engine == MongoDB:
		args = append(args, "sh", "-c", mongoScript, "sh", d.PasswordFile)
	case d.Engine == MariaDB, d.Engine == MySQL:
		args = append(args, "sh", "-c", cnfScript, "sh", d.PasswordFile)
	default:
		args = append(args, "sh", "-c", envScript, "sh", passwordEnv, d.PasswordFile)
	}
	return append(args, tool...)
}

// dumpArgs returns the podman arguments that write a dump to standard
// output.
func (d Database) dumpArgs() []string {
	switch d.Engine {
	case Postgres:
		// The custom format is compressed, and pg_restore can load it
		// in one transaction.
		return d.wrap("PGPASSWORD", "pg_dump", "--format=custom", "--no-owner", "--no-privileges",
			"--username", d.User, "--dbname", d.Database)
	case MariaDB:
		return d.wrap("", "mariadb-dump", "--single-transaction", "--routines", "--triggers",
			"--events", "--add-drop-database", "--user", d.User, "--databases", d.Database)
	case MySQL:
		// --set-gtid-purged=OFF: the dump loads into a server with a
		// different GTID history. --no-tablespaces: the dump needs no
		// PROCESS privilege.
		return d.wrap("", "mysqldump", "--single-transaction", "--routines", "--triggers",
			"--events", "--add-drop-database", "--set-gtid-purged=OFF", "--no-tablespaces",
			"--user", d.User, "--databases", d.Database)
	}
	tool := append([]string{"mongodump", "--archive", "--gzip", "--quiet"}, d.mongoAuth()...)
	if d.ReplicaSet {
		tool = append(tool, "--oplog")
	} else if d.Database != "" {
		tool = append(tool, "--db", d.Database)
	}
	return d.wrap("", tool...)
}

// loadArgs returns the podman arguments that load a dump from standard
// input and replace the data that the database has.
func (d Database) loadArgs() []string {
	switch d.Engine {
	case Postgres:
		return d.wrap("PGPASSWORD", "pg_restore", "--clean", "--if-exists", "--no-owner", "--no-privileges",
			"--single-transaction", "--exit-on-error", "--username", d.User, "--dbname", d.Database)
	case MariaDB:
		return d.wrap("", "mariadb", "--user", d.User)
	case MySQL:
		return d.wrap("", "mysql", "--user", d.User)
	}
	tool := append([]string{"mongorestore", "--archive", "--gzip", "--quiet", "--drop"}, d.mongoAuth()...)
	if d.ReplicaSet {
		tool = append(tool, "--oplogReplay")
	} else if d.Database != "" {
		tool = append(tool, "--nsInclude", d.Database+".*")
	}
	return d.wrap("", tool...)
}

func (d Database) mongoAuth() []string {
	if d.PasswordFile == "" {
		return nil
	}
	return []string{"--username", d.User, "--authenticationDatabase", "admin"}
}

// Transactional reports whether a load that fails leaves the old data.
// PostgreSQL loads in one transaction. The other engines do not: a
// failed load leaves a part of the new data.
func (d Database) Transactional() bool { return d.Engine == Postgres }

// Dump writes a dump of the database to w.
func (d Database) Dump(ctx context.Context, env *Env, w io.Writer) error {
	if err := env.Pipe(ctx, nil, w, "podman", d.dumpArgs()...); err != nil {
		return fmt.Errorf("dump the database %s: %w", d.Name, err)
	}
	return nil
}

// Load loads a dump from r and replaces the data of the database.
func (d Database) Load(ctx context.Context, env *Env, r io.Reader) error {
	if err := env.Pipe(ctx, r, io.Discard, "podman", d.loadArgs()...); err != nil {
		return fmt.Errorf("load the database %s: %w", d.Name, err)
	}
	return nil
}

var versionNumber = regexp.MustCompile(`(\d+)\.(\d+)`)

// Version returns the version of the server program in the container,
// for example "18.1" or "8.0". It needs no login.
func (d Database) Version(ctx context.Context, env *Env) (string, error) {
	program := map[Engine]string{Postgres: "postgres", MariaDB: "mariadbd", MySQL: "mysqld", MongoDB: "mongod"}[d.Engine]
	out, err := env.Run(ctx, nil, "podman", "exec", d.Container, program, "--version")
	if err != nil {
		return "", fmt.Errorf("read the version of the database %s: %w", d.Name, err)
	}
	v := versionNumber.FindString(string(out))
	if v == "" {
		return "", fmt.Errorf("database %s: no version in %q", d.Name, strings.TrimSpace(string(out)))
	}
	return v, nil
}

// CanLoad returns an error if a server with the version server must not
// load a dump from a server with the version dump. No engine loads the
// dump of a newer release. PostgreSQL names a release with the first
// number. The other engines use the first two numbers.
func (d Database) CanLoad(dump, server string) error {
	a, b := versionNumber.FindStringSubmatch(dump), versionNumber.FindStringSubmatch(server)
	if a == nil || b == nil {
		return fmt.Errorf("database %s: versions %q and %q are not valid", d.Name, dump, server)
	}
	n := 2
	if d.Engine == Postgres {
		n = 1
	}
	for i := 1; i <= n; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x > y {
			return fmt.Errorf("database %s: the dump comes from %s %s, and the server is the older %s", d.Name, d.Engine, dump, server)
		}
		if x < y {
			break
		}
	}
	return nil
}
