<!-- ste-lint: disable-file ghost-flag -->
<!-- The flags of the database tools are not flags of the ctl binary. -->

# Backup and restore in a ctl binary

## BLUF

This file shows how the template saves and loads the config files, the secrets, and the databases of a service.
`backup` writes one file, encrypted with age to a backup key that is not on the host.
`restore` checks the file before the first change.
The code has tests against a fake host for PostgreSQL, MariaDB, MySQL, and MongoDB 7 and 8.
No test ran against a real database server.
Run `check-host.sh` and one restore on a test host first.

## Usage

```text
examplectl backup keygen --out KEYFILE
examplectl backup [--out FILE]
examplectl restore FILE --identity-file KEYFILE [--check] [--yes]
```

## Keys

A ctl binary has two keys, and they have different purposes.

| Key | Where | Purpose | In a backup |
|---|---|---|---|
| Store key | `secrets/identity.cred`, encrypted by `systemd-creds` | Opens the secret store of this host | No |
| Backup key | A file that the operator keeps away from the host | Opens each backup | No |

The store key is not in a backup, because a different host cannot use it.
`systemd-creds` binds it to the key of the host, and to the TPM if the host has one.
A backup has the value of each secret.
`restore` encrypts the values again with the store key of the host that it runs on.

`backup keygen` makes the backup key.
It writes the private key to `KEYFILE` and the public key to the settings.
The host then has only the public key: it can make a backup without a person, and it cannot open one.

CAUTION: Move `KEYFILE` to a place that is not the host, and keep two copies. Without it, no backup can be loaded.

To use a key from the `age-keygen` program, write its public key into `backup.recipients` in the settings file.
A backup can have more than one recipient.

## Content of a backup

A backup is a tar stream, encrypted with age.
The default path is `backups/NAME-TIME.tar.age` in the state directory, with mode 0600.

| Path in the archive | Content | `restore` loads it |
|---|---|---|
| `manifest.json` | Service, version, time, image digests, database versions, and the size and SHA-256 of each file | Reads it first |
| `ctl/settings.yaml` | The settings file | No. It is there to build a lost host again by hand. |
| `ctl/state.json` | The image pins | No. `restore` shows a note if the image digest differs. |
| `files/PATH` | Each file of the list `configFiles`, a path below the config directory | Yes |
| `secrets/NAME` | The value of each secret in the store | Yes, unless the secret has `HostBound: true` |
| `db/NAME` | The dump of each entry of the list `databases` | Yes |

Set `HostBound: true` for a secret that belongs to one host.
An example is the password that `init` generated for the database server of this host.
The server on a new host has a different password, and the old value locks the service out.
Do not set it for a key that the data needs, for example a key that encrypts columns.

## What a project declares

The project package has three lists.
The example service has no database and no config file, so two lists are empty in the template.

```go
var databases = []ctlkit.Database{
	{Name: "main", Engine: ctlkit.Postgres, Container: "example-postgres",
		Database: "example", User: "postgres"},
	{Name: "legacy", Engine: ctlkit.MariaDB, Container: "example-mariadb",
		Database: "legacy", User: "root", PasswordFile: "/run/secrets/db-password"},
	{Name: "shop", Engine: ctlkit.MySQL, Container: "example-mysql",
		Database: "shop", User: "root", PasswordFile: "/run/secrets/db-password"},
	{Name: "events", Engine: ctlkit.MongoDB, Container: "example-mongo",
		User: "root", PasswordFile: "/run/secrets/db-password", ReplicaSet: true},
}

var configFiles = []string{"app/config.json", "caddy/Caddyfile"}

var secrets = []secretSpec{
	{Name: "app-key", Generated: 32, Podman: "example-app-key"},
	{Name: "db-password", Generated: 24, Podman: "example-db-password", HostBound: true},
}
```

## Engines

The dump and the load run the tools of the database image, in the container, through `podman exec -i`.
The tool version then always matches the server, and the host needs no database client.
The dump goes through a pipe to a file in the state directory and from there into the archive.

| Engine | Dump | Load | A failed load |
|---|---|---|---|
| PostgreSQL | `pg_dump --format=custom --no-owner --no-privileges` | `pg_restore --clean --if-exists --single-transaction --exit-on-error` | Keeps the data from before |
| MariaDB | `mariadb-dump --single-transaction --routines --triggers --events --add-drop-database --databases DB` | `mariadb` | Can leave a part of the new data |
| MySQL | `mysqldump`, the same options, and `--set-gtid-purged=OFF --no-tablespaces` | `mysql` | Can leave a part of the new data |
| MongoDB 7 and 8, replica set | `mongodump --archive --gzip --oplog` | `mongorestore --archive --gzip --drop --oplogReplay` | Can leave a part of the new data |
| MongoDB 7 and 8, one database | `mongodump --archive --gzip --db DB` | `mongorestore --archive --gzip --drop --nsInclude 'DB.*'` | Can leave a part of the new data |

- MongoDB 7 and MongoDB 8 use the same commands.
  The tools come from the image, so each server gets the tools of its release.
- `--oplog` makes a MongoDB dump consistent at one moment.
  It needs a replica set, and it covers all databases.
- A dump covers the named database.
  It does not cover the users and roles of the server.
  `init` makes them, from the secrets of the host.
- `restore` refuses a dump from a newer release than the server.
  PostgreSQL names a release with the first number of the version, and the other engines with the first two.
- A dump from an older release loads.
  For MongoDB, load a dump only into the same release or the next one.

### Passwords

A password is never an argument on the host.
The unit mounts the password as a file in the container, and `PasswordFile` names that file.

| Engine | How the tool gets the password, in the container |
|---|---|
| PostgreSQL | No password for the user `postgres` on the local socket. With `PasswordFile`, the environment variable `PGPASSWORD`. |
| MariaDB, MySQL | A temporary option file with a `[client]` section, given with `--defaults-extra-file`. |
| MongoDB | A temporary config file, given with `--config`. |

A small shell script in the container makes the temporary file with mode 0600 and removes it at the end.
The values are arguments of the script, not text in it.
The password must not contain a quote character or a backslash.
A secret that `init` generates is hexadecimal text.

### Unit lines for each engine

Each database container reads its password from a file that podman mounts.
The image references are examples. Use the registry of the organization and let `init` pin the digest.

```ini
# example-postgres.container
[Container]
ContainerName=example-postgres
Image={{.PostgresImage}}
Secret=example-db-password,type=mount,target=/run/secrets/db-password,mode=0400
Environment=POSTGRES_PASSWORD_FILE=/run/secrets/db-password
Environment=POSTGRES_DB=example
Volume=example-pgdata.volume:/var/lib/postgresql:Z
```

```ini
# example-mariadb.container
[Container]
ContainerName=example-mariadb
Image={{.MariaDBImage}}
Secret=example-db-password,type=mount,target=/run/secrets/db-password,mode=0400
Environment=MARIADB_ROOT_PASSWORD_FILE=/run/secrets/db-password
Environment=MARIADB_DATABASE=legacy
Volume=example-mariadb.volume:/var/lib/mysql:Z
```

```ini
# example-mysql.container
[Container]
ContainerName=example-mysql
Image={{.MySQLImage}}
Secret=example-db-password,type=mount,target=/run/secrets/db-password,mode=0400
Environment=MYSQL_ROOT_PASSWORD_FILE=/run/secrets/db-password
Environment=MYSQL_DATABASE=shop
Volume=example-mysql.volume:/var/lib/mysql:Z
```

```ini
# example-mongo.container, for MongoDB 7 and 8
[Container]
ContainerName=example-mongo
Image={{.MongoImage}}
Secret=example-db-password,type=mount,target=/run/secrets/db-password,mode=0400
Environment=MONGO_INITDB_ROOT_USERNAME=root
Environment=MONGO_INITDB_ROOT_PASSWORD_FILE=/run/secrets/db-password
Exec=--replSet rs0 --keyFile /run/secrets/mongo-keyfile
Volume=example-mongo.volume:/data/db:Z
```

The mount path of the PostgreSQL volume is for PostgreSQL 18.
An older release uses `/var/lib/postgresql/data`.
A MongoDB replica set also needs a key file secret and one `rs.initiate()` call, which `init` does.

## What the commands do

`backup` does these steps:

1. Take the lock.
2. Read the version of each database server.
3. Dump each database to a file in a directory that only the owner can read.
4. Write the archive to a temporary file, and rename it.
5. Remove the dump files.

`restore` does these steps:

1. Decrypt the complete archive and compare each file with the manifest.
2. Compare the service name, the engines, and the database versions with the host.
3. With `--check`, stop here.
4. Ask the operator to type the name of the service. `--yes` skips this step.
5. Make a backup of the data that the host has, as `pre-restore-TIME.tar.age`.
6. Stop the service. The database containers stay.
7. Load the secrets and the config files.
8. Load each database.
9. Do the steps of `init`: give podman the secrets, start the service, and wait for the health request.

An error in steps 1 to 5 ends with `Nothing changed`.
An error in step 8 names the backup of step 5, and the service stays stopped.

`update` makes a backup as `pre-update-TIME.tar.age` before it changes the image of a service with a database.
`update` and `restore` keep the newest three of their backups.
`backup` keeps all files that the operator makes.

To build a lost host again:

1. Install the ctl binary.
2. Run `init` with the same flags as before.
3. Copy the backup and the backup key to the host.
4. Run `restore FILE --identity-file KEYFILE`.
5. Remove the backup key from the host.

## Examples

Make the backup key one time, then a backup:

```console
$ examplectl backup keygen --out /root/example-backup.key
created   backup key /root/example-backup.key
changed   settings: backup recipient age1...
note      move /root/example-backup.key to a safe place that is not this host. Without it, no backup can be loaded
$ examplectl backup --out /mnt/backup/example.tar.age
ok        dump of the database main, postgres 18.1
created   backup /mnt/backup/example.tar.age: 2 secrets, 1 databases, 2 config files
```

Test a backup file, then load it:

```console
$ examplectl restore /mnt/backup/example.tar.age --identity-file ./example-backup.key --check
ok        archive of example from 2026-01-02 03:04 UTC, made by examplectl v1.4.2: 6 files, all complete
note      --check: nothing changed
$ examplectl restore /mnt/backup/example.tar.age --identity-file ./example-backup.key
```

## Caveats

- The dump files and the extracted archive are plain text on the disk of the host until the command ends.
  They lie in the state directory with mode 0600.
- A backup does not have the data volumes of a service that are not a database, for example uploaded files.
  Add them to the archive in the project code, or save the volume with a different tool.
- A backup does not have the registry auth file and the store key.
  `init` makes both again.
- The host cannot test that a backup opens, because it does not have the backup key.
  Run `restore --check` on a machine that has the key.
