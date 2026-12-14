---
name: scuq-ctl
description: >
  Rules and a Go template for a ctl binary: one static program, for
  example examplectl, that installs, updates, and operates the containers
  of one project on a host. Load when you plan, write, extend, or review
  such a binary: commands, exit codes, step output, Quadlet units, image
  pins, registry login, the encrypted secret store, update with rollback,
  self-update from GitLab or GitHub, status, doctor, and tests.
---

# scuq-ctl

This skill gives the rules for a ctl binary and a Go template that obeys them.
A ctl binary is one static program that installs, updates, and operates the containers of one project on one host.
Its name is the project name and `ctl`, for example `examplectl`.

The rules come from nine ctl binaries that exist.
`reference/analysis.md` compares them, and names the source and the reason of each rule.
When an existing ctl binary and this file disagree, this file decides for new code.

## 1. Kinds of ctl binary

| Kind | Example | Sections that apply |
|---|---|---|
| Deployment ctl: installs and updates containers on a host | chalkctl, ftctl, vudctl, ztctl, brosmsctl, dspctl, ai-vudctl | All |
| Admin client: changes the data of one service through its API | dirctl | 2, 3, 8, 13, 16, 17 |
| Pipeline controller: runs only in CI jobs against a remote system | as3ctl | 2, 3, 8, 13, 16, 17 |

Before you write code, find the kind.
If the task does not say it, ask.

## 2. Layout and build

- `cmd/NAMEctl/main.go` has fewer than 20 lines.
  It sets the version and calls `Main`.
- `internal/NAMEctl/` has the commands of the project, one file for each command group.
- `internal/ctlkit/` has the shared parts.
  Copy it from the template and keep it without change.
- `Main(args, env)` returns the exit code.
  Only `main` calls `os.Exit`.
- Use the `flag` package of the standard library.
  Do not add a command-line framework.
- The ctl binary can live in the module of the service.
  Then it shares the module, but it does not import the server packages.
- Build with `CGO_ENABLED=0`, `-trimpath`, and `-ldflags "-s -w -X main.version=VERSION"`.
- Build for `linux/amd64` and `linux/arm64` with `GOAMD64=v1`.
  A binary for a newer processor level does not start on an older host, and `update` then cannot replace it.
- Use one version variable.
  `NAMEctl version` prints only the version.
- The release files are `NAMEctl-linux-ARCH` and `SHA256SUMS`.
  `build.sh` makes them.

## 3. Command line

### Exit codes

| Code | Meaning |
|---|---|
| 0 | The command did its work, or found no work to do. `help` also exits with 0. |
| 1 | The command failed, or `status` or `doctor` found a problem. |
| 2 | The command line is not correct. |

- Return `ctlkit.Usagef` for each error in the command line, also for a setting value that is not valid.
- Do not find a usage error by the text of an error.

### Flags

- Long flags have two hyphens: `--image`.
  Only `-f`, `-n`, and `-h` are short.
- A flag can stand before or after a positional argument.
  Use `ctlkit.ParseFlags`.
- Refuse a positional argument that the command does not use.
- A boolean flag that reads a secret from standard input ends with `-stdin`.
- `--yes` skips a confirmation.
  `--force` is not a flag of this standard: a command that is safe to run again does not need it.
- One usage text in one constant shows all commands, all flags, the exit codes, and the environment variables.
  Keep it and the code the same.

### Output

- Progress goes to standard error, as step lines.
- Data goes to standard output: a table, JSON, a generated password, the result line.
- A step line is a state word, padded to nine characters, and a text.

| State word | Meaning | Changes the host |
|---|---|---|
| `ok` | A check passed. | No |
| `kept` | The thing exists and is correct. | No |
| `note` | Information for the operator. | No |
| `warn` | A problem that does not stop the command. | No |
| `created`, `changed`, `started`, `restarted`, `stopped`, `removed` | The step did this. | Yes |

- Use `changed` when a thing existed and is different now.
  Do not use `created` for it.
- `init`, `update`, and `rollback` write a last line to standard output: `result: changed` or `result: unchanged`.
  An automation tool reads this line.
- `status` and `doctor` accept `--json`.
- Do not use color.
  A level is always a word: `OK`, `WARN`, `FAIL`.
- An error message names the thing, the cause, and the next command.
  If the command stopped before the first write, the message ends with `Nothing changed`.
- Never write a secret, a response body, or a request header in a message.

## 4. Commands

Use these names for these purposes in every deployment ctl.

| Command | Purpose | Necessary |
|---|---|---|
| `init` | Install, or apply changed settings. Safe to run again. | Always |
| `up`, `down`, `restart` | Start, stop, and restart the services. | Always |
| `status [--json]` | Show the services. Exit with 1 if one does not work. | Always |
| `doctor [--json]` | Check the host and the files. Exit with 1 on a failure. | Always |
| `logs [-f] [-n LINES]` | Show the journal. | Always |
| `update [--check] [--version vX.Y.Z]` | Install the newest release. | Always |
| `rollback` | Go back to the image before the last update. | Always |
| `secret set NAME`, `list`, `delete NAME`, `rekey` | Manage the secret store. | Always |
| `uninstall [--purge --yes]` | Remove the service. With `--purge`, also data and secrets. | Always |
| `version`, `help` | Print the version, print the usage. | Always |
| `backup [--out FILE]`, `backup keygen --out KEYFILE` | Save the config files, the secrets, and the databases in one encrypted file. | Always |
| `restore FILE --identity-file KEYFILE [--check] [--yes]` | Load a backup. | Always |
| `proxy init`, `proxy reload` | Operate a TLS proxy container. | If the ctl binary owns TLS |

- Do not show a command in the usage text before it works.
- Do not add a second command for a purpose in the table.
  For example, `install` is `init`.

## 5. Deployment target

- The target is podman 5.0 or later with Quadlet (the systemd generator of podman that makes a service from a unit file).
- A project selects one scope and keeps it.

| Scope | When | Files |
|---|---|---|
| `ctlkit.User` | The default. Rootless podman, the systemd manager of one user. | `~/.config/NAME/`, `~/.local/state/NAME/`, `~/.config/containers/systemd/` |
| `ctlkit.System` | The service needs a privilege that a user cannot get, for example a port below 1024 without a sysctl change. | `/etc/NAME/`, `/var/lib/NAME/`, `/etc/containers/systemd/` |

- In the scope `User`, refuse to run as root.
  In the scope `System`, refuse to run without root.
- Unit files are templates in `templates/*.tmpl`, embedded with `go:embed`.
  `ctlkit.RenderUnits` fails on a key that the data does not have.
- Each unit file starts with a comment that says which command writes it.
- The ctl binary owns the unit files.
  The operator changes a setting with a flag of `init`, not with an editor.
- A unit file has no `${...}`.
  Quadlet expands a variable before an `EnvironmentFile` loads, and gives an empty string without an error.
- A unit file has no secret.
  Its mode is 0644.
- Each application container has `ReadOnly=true`, `DropCapability=ALL`, and `NoNewPrivileges=true`.
  Add a capability back only with a comment that gives the reason.
- Mount a volume with `:Z` on a host with SELinux.
- Do not write a config file into a container when the program in the container also accepts flags or environment values.
  A file that the program ignores is a second source of truth that loses without a message.
- Do not add support for docker, for compose, or for `podman run` with a restart policy.
  If a project must have one of them, record the reason in a decision record.

## 6. Images

- Each image is a setting with a full reference: registry host, path, and tag.
  `ctlkit.CheckRef` refuses a short name such as `postgres:18`, because podman refuses it without a terminal.
- The tag in the settings can be a version, `v1.4.2`, or a moving tag, `approved` or `stable`.
- A unit file has only `REPOSITORY@sha256:DIGEST`.
  `init` and `update` pull the reference, read the digest, and write the pin.
  A restart or a reboot then never starts a different image.
- `state.json` holds, for each image, the reference, the digest, and the reference and digest before the last update.
- `init` pulls only when the reference is new.
  Only `update` follows a moving tag.
- An image that the organization builds or approves comes from the internal registry.
  An image from a public registry comes through a proxy cache of the internal registry, when the organization has one.
- Sidecar images, for example a database or a proxy, obey the same rules as the application image: a setting, a digest pin, and a rollback.

### Registry login

| Case | Settings | Secret |
|---|---|---|
| Anonymous pull | No `registry.user` | None |
| Login | `registry.host` and `registry.user` | `registry-password` in the secret store |

- The ctl binary logs in before each pull, with the password on standard input.
- The auth file is `registry-auth.json` in the config directory.
  The default auth file of podman lies in `$XDG_RUNTIME_DIR`, which a reboot empties.
- Use a robot account or a deploy token with pull permission only.

### Verification

- If the tag is a version, compare the image label `org.opencontainers.image.version` with the tag after the pull.
  If they differ, stop with `Nothing changed`.
- If the project signs its images, check the signature of the digest, not of the tag.
  Then pin that digest.
- A flag that skips this check writes a `warn` step each time.

## 7. Settings

- One file, `NAMEctl.yaml`, with mode 0600, holds what the operator wants.
- `state.json` holds what the host has.
  The operator does not change it.
- A flag of `init` is the only way to change a setting.
  Only a flag that the operator typed changes its setting.
  Use `ctlkit.Given`.
- A later run without flags uses the stored settings.
- `Settings.Check` returns all errors, not only the first.
- A key that the binary does not know is a `warn` step, not an error.
  Then an older binary can read the file of a newer one.
- Each generated file comes from the settings and the state.
  Do not keep the same value in two files that a command must change together.
- Write each file with `ctlkit.WriteFile`: a temporary file, the mode, a rename.
  `os.WriteFile` does not change the mode of a file that exists, and a crash can leave half a file.

## 8. Secrets

### Input

- A secret enters only from the first line of standard input, from a file with mode 0600, or from a prompt without echo.
- Never accept a secret as a flag value or in an environment variable of a command that the ctl binary starts with arguments.
  All local users can read the arguments of a process.
- `init` generates each secret that no person must know, with `Store.Ensure`.
  The value is hexadecimal text, which needs no quoting in a URL, a unit file, or a shell.
- If a person needs a generated password, show it one time on standard output.
  If a flag names a file, write it there with mode 0600 and do not show it.

### Store

- The store is `secrets/` in the config directory, with mode 0700.
- Each secret is one file `NAME.age` with mode 0600, encrypted with age (https://age-encryption.org) to one X25519 identity.
- The ctl binary gets the identity, the store key, from the first source that has it:
  1. The systemd credential `NAMEctl-identity` in `$CREDENTIALS_DIRECTORY`.
     A unit that runs the ctl binary, for example a timer, gets it with `LoadCredentialEncrypted=`.
  2. The file `secrets/identity.cred`.
     `init` makes it with `systemd-creds encrypt`, which binds it to the key of the host, and to the TPM if the host has one.
     In the scope `User`, the call has `--user` and needs systemd 256 or later.
  3. The file `secrets/.identity`, as text with mode 0600.
     The store uses it only when `systemd-creds` cannot encrypt on the host.
- If the store key is a text file, `init` writes a `warn` step with the cause, and `doctor` shows a warning.
- `secret rekey` makes a new store key, encrypts all secrets again, and moves a text file key to `systemd-creds` when that works now.
- A copy of the config directory on a different host cannot open the secrets, because the store key does not leave the host.
  The backup of section 12 is the way to move secrets.

CAUTION: No source protects against root on the same host, and none protects against the same user. A text file key protects only a copy that does not include the file. Say this in the README.

- The list `secrets` in the project package names each secret.
  `secret set` refuses other names, and `secret list` shows the name, the state, and the purpose, never a value.

### Delivery to a container

- The ctl binary gives a secret to podman as a podman secret, on standard input.
  `ctlkit.Podman.PutSecret` replaces it only when the value is different.
- The unit mounts it as a file: `Secret=NAME,type=mount,target=/run/secrets/KEY,mode=0400`.
- Use `type=env` only when the program in the container cannot read a file.
- Never write a secret into `Environment=`, into an `Exec=` line, or into the arguments of `podman run`.

### Secrets of the forge and of a pipeline

- The host holds only read credentials for a forge (GitLab or GitHub).
  Use a deploy token or a fine-grained token that can read the repository and the release files.
  The secret name is `release-token`.
- A CI pipeline keeps its credentials in masked and protected CI variables, or gets them from OpenBao at run time.
- A pipeline controller reads its credentials from OpenBao with AppRole or a JWT, reads one time, and revokes the token.
  Only the OpenBao login material lies in the forge.
- Never commit a secret, also not an encrypted one, to the repository of the service.
- Never print a CI variable or its length in a job log.

## 9. The init command

`init` does these steps in this order:

1. Parse the flags.
2. Check the user of the process and take the lock.
3. Load the settings, change only the settings that the operator typed, and check them.
4. Check the host with `ctlkit.CheckHost` and the checks of the project.
   If a check fails, show all failures, each with the command that corrects it, and stop with `Nothing changed`.
5. Store a secret from standard input.
6. Pull an image whose reference is new, and read its digest.
   If the pull fails, stop with `Nothing changed`.
7. Save the settings.
8. Make the generated secrets and give podman the secrets that a container reads.
9. Write the unit files.
10. Save `state.json`.
    This step comes before the first service starts, so that a failed start leaves a state that `status` and the next run can read.
11. Reload systemd, if a unit file changed.
12. Start a service that does not run.
    Restart a service whose unit file or secret changed.
13. Wait until the service answers its health request.
14. Write the result line.

- Each step compares before it writes.
  A second run with the same settings writes only `kept` and `ok` steps, starts nothing, and ends with `result: unchanged`.
- `--no-start` does steps 1 to 11.
- Do not add `--force` to make a second run possible.
- Step 4 has a check for each host condition that makes a container fail later without a clear message.
  Examples are the podman version, linger, cgroup delegation, the first unprivileged port, and a subordinate ID range.

## 10. The update and rollback commands

`update` does these steps in this order:

1. Find the release: `--version`, or the newest tag `vX.Y.Z` of the release source.
2. With `--check`, print the installed and the available version and stop.
3. If the release is not the version of the binary, replace the binary.
   Then start the new binary with `update --version TAG --handoff` and return its exit code.
4. Pull the image.
   If the configured tag is a version, the new reference has the release tag.
   If it is a moving tag, the reference stays.
5. Compare the version label, if the tag is a version.
6. If the digest is the same, write `kept` and stop.
7. Make a backup, if the service has a database.
8. Write the pin, restart the service, and wait for the health request.
9. If the service does not answer, write the pin from before, restart, and exit with 1.

- Steps 1 to 7 change nothing that the service uses.
  An error there ends with `Nothing changed`.
- The handoff in step 3 makes the unit files come from the version that the host runs after the update.
- `ctlkit.SelfUpdate` checks the download against `SHA256SUMS`, keeps the old binary as `NAMEctl.prev`, and replaces the binary with one rename.
- `SHA256SUMS` comes from the same source as the binary.
  It finds a damaged download.
  It does not prove the author.
  If the project signs its releases, check the signature also.
- `rollback` writes the reference and digest from before the last update and restarts.
  A second `rollback` goes forward again.
- A health request is necessary.
  A running container is not a working service: a container in a restart loop also runs.
- `update` takes the lock, so a timer and an operator cannot run it at the same time.
- A timer unit for `update` calls only flags that `update` has.
  Add a test that parses the `ExecStart` line of the timer service.

### Release source

| Setting `release.forge` | Tags | Files | Token |
|---|---|---|---|
| `gitlab` | `PROJECT.git/info/refs` | Generic package registry, `PACKAGE/TAG/FILE` | Deploy token with `read_repository` and `read_package_registry` |
| `github` | `REPO.git/info/refs` | Release assets | None for a public repository. A fine-grained token with read access to contents for a private one. |
| empty | None | None | None. `update` pulls the configured tag again and does not replace the binary. |

`ctlkit.GitLab` and `ctlkit.GitHub` implement both.
The host needs no git, and the token needs no API scope on GitLab.

## 11. The status, doctor, and logs commands

- `status` shows the version of the ctl binary, each image with its digest, each service with its state, and the answer of the health request.
- `status` shows the digest that the unit file pins, not only the tag in the settings.
- `status` and `doctor` exit with 1 when a check has the level `fail`.
  Monitoring can then use them.
- `doctor` does the host checks of `init`, the checks of `status`, and the checks of the files.
  The file checks find a wrong mode in the secret store and a unit file that differs from the settings.
- Each check that is not `ok` names the command that corrects it.
- `logs` shows the journal of the services of the project.
- For the levels, the words, and the layout of a status report, load the scuq-hmi-semantics skill.

## 12. Commands that destroy data

- A command that destroys data asks the operator to type the name of the service.
  Use `ctlkit.Confirm`.
- `--yes` skips the question.
  Without a terminal and without `--yes`, the command refuses.
- Each command that removes a volume, a database, or the secret store has the confirmation.
  Do not protect one such command and forget a different one.
- `uninstall` without `--purge` keeps the data, the secrets, and the settings, and says so.

### Backup and restore

`reference/backup.md` gives the archive layout, the commands for each database engine, and the unit lines.

- A backup is one file, encrypted with age to a backup key.
  `backup keygen` makes the key, writes the private key to a file, and stores the public key in the settings.
- The host has only the public key.
  It can make a backup without a person, and it cannot open one.
- A backup has the settings, `state.json`, the files of the list `configFiles`, the value of each secret, and a dump of each entry of the list `databases`.
- A backup does not have the store key.
  `restore` encrypts the secret values again with the store key of its host.
- A secret with `HostBound: true` belongs to one host, for example a generated database password.
  `restore` does not load it.
- A dump runs the tool of the database image in the container.
  `ctlkit.Database` has PostgreSQL, MariaDB, MySQL, and MongoDB.
- A database password goes from a mounted file into the environment or a temporary option file of the tool, in the container.
- `backup` writes to a temporary file and renames it.
- `restore` decrypts the complete archive and compares each file with the manifest before the first change.
  `restore --check` stops there.
- `restore` refuses an archive of a different service, a dump of a different engine, and a dump from a newer database release than the server.
- `restore` makes a backup of the data from before, stops the service, loads, and then does the steps of `init`.
- Only PostgreSQL loads in one transaction.
  For the other engines, the error of a failed load names the backup from before.
- `update` makes a backup before it changes the image of a service with a database.
  `update` and `restore` keep the newest three of their backups.

## 13. Host abstraction and tests

- Each call that leaves the process goes through `ctlkit.Env`: commands, time, sleep, the user ID, the environment, HTTP, standard input and output.
- Give the context to each command and each request.
- Never start a shell.
  Never build a command line from text.
- Limit the size of each HTTP response that the binary reads.
- Tests use a fake host that records each command and holds the state of images, podman secrets, and services.
  `internal/examplectl/examplectl_test.go` has one.
- Tests need no network, no podman, and no systemd.

Each deployment ctl has tests for:

- `init` two times: the second run starts nothing and ends with `result: unchanged`
- No secret in an argument, in the output, or as text in a file
- `init` on a host that is not ready: exit code 1, `Nothing changed`, and no settings file
- `update` with a new digest, with the same digest, and with an image that does not answer
- `rollback`
- `update` from a release: the checksum, the handoff, and a version label that is not correct
- `status` for a service that works, one that is stopped, and no installation
- Each command that destroys data, without `--yes` and without a terminal
- `backup` and `restore`: the data comes back, and no secret or data is text in the archive
- `restore` with a wrong key, a cut archive, and a dump from a newer release: nothing changes
- Each usage error, with exit code 2
- Each template: all keys render, and no unit has `${`

## 14. Release pipeline

- A tag `vX.Y.Z` makes a release.
  A tag that is not a version starts no pipeline.
- The pipeline runs `bash build.sh TAG` and publishes `dist/*`.
- On GitLab, it uploads to the generic package registry with the header `JOB-TOKEN`.
- On GitHub, it attaches the files to the release.
- The image build sets the label `org.opencontainers.image.version` to the tag without the `v`, or with it.
  `update` accepts both.
- Pin each tool that the pipeline installs to a version.
  A check that moves fails a commit that changed nothing.
- The pipeline does not deploy.
  The operator or a timer runs `update` on the host.
- `reference/ci/gitlab-ci.yml` and `reference/ci/github-release.yml` are the two pipelines.
  No pipeline ran them: check them in the first release of the project.

## 15. The template

`reference/template/` is a complete ctl binary, `examplectl`.
It installs one container with one volume, one network, and one secret, in the scope `User`.

| File | Content |
|---|---|
| `cmd/examplectl/main.go` | The version variable and the call of `Main` |
| `internal/examplectl/examplectl.go` | Names of the project, usage text, `Main`, command switch, `open` |
| `internal/examplectl/settings.go` | `Settings`, `Defaults`, `Check`, the lists `secrets`, `databases`, and `configFiles` |
| `internal/examplectl/init.go` | `init`, `converge`, `pull`, `startService` |
| `internal/examplectl/update.go` | `update`, `rollback`, `switchImage`, `source` |
| `internal/examplectl/status.go` | `status`, `doctor` |
| `internal/examplectl/lifecycle.go` | `up`, `down`, `restart`, `logs`, `uninstall` |
| `internal/examplectl/secret.go` | `secret set`, `list`, `delete`, `rekey` |
| `internal/examplectl/backup.go` | `backup`, `backup keygen`, `restore` |
| `internal/examplectl/templates/` | Three Quadlet units |
| `internal/examplectl/examplectl_test.go` | The fake host and the tests of section 13 |
| `internal/ctlkit/cli.go` | Exit codes, `UsageError`, `ParseFlags`, `Given` |
| `internal/ctlkit/env.go` | `Env`, `DefaultEnv`, `ReadLine` |
| `internal/ctlkit/step.go` | `Steps`, the state words, the result line |
| `internal/ctlkit/scope.go` | `Scope`, `Paths` |
| `internal/ctlkit/fsutil.go` | `WriteFile`, `EnsureDir`, `Lock` |
| `internal/ctlkit/settings.go` | `LoadYAML`, `SaveYAML` |
| `internal/ctlkit/secret.go` | `Store`: the age secret store |
| `internal/ctlkit/podman.go` | `Podman`: login, pull, digest, label, podman secrets. `CheckRef`, `PinnedRef` |
| `internal/ctlkit/systemd.go` | `Systemd`, `Unit`, `RenderUnits`, `WriteUnits` |
| `internal/ctlkit/state.go` | `State`, `Image`, `Pin` |
| `internal/ctlkit/health.go` | `WaitHTTP`, `Confirm` |
| `internal/ctlkit/release.go` | `Source`, `GitLab`, `GitHub`, `Download`, `SelfUpdate` |
| `internal/ctlkit/doctor.go` | `Report`, `Check`, `CheckHost` |
| `internal/ctlkit/archive.go` | `Archive`, `Manifest`, `Extract`: the backup file |
| `internal/ctlkit/database.go` | `Database`: dump and load for four engines |
| `build.sh` | Format check, vet, test, static build for two architectures, `SHA256SUMS` |

To start a new ctl binary:

1. Copy `reference/template/` to the project.
   If the project has a Go module, copy `cmd/examplectl/` and the two directories under `internal/` into it, and add `filippo.io/age` and `gopkg.in/yaml.v3` to its `go.mod`.
2. Rename `examplectl` to the name of the binary and `example` to the name of the service: directories, the module or import paths, the constants in `examplectl.go`, and `name` in `build.sh`.
3. Set the constant `scope`.
4. Replace `Settings`, `Defaults`, `Check`, and the lists `secrets`, `databases`, and `configFiles`.
5. Replace the unit templates and the data that `units` gives them.
6. Change `converge`, `checkService`, and `uninstall` for the containers of the project.
7. Change the usage text.
8. Change the fake host and the tests.
9. Keep `internal/ctlkit/` without change, unless a rule in this file is missing from it.
10. Run `go mod tidy`, then `bash build.sh`.

The template does not have these parts.
Write them with the rules of this file when the project needs them:

- More than one container: one entry in `state.json` and one setting for each image, and a start order
- A database container: `reference/backup.md` has the unit lines, and the template has the backup code
- A backup of a data volume that is not a database
- A TLS proxy container
- A signature check for images and releases
- A timer unit for `update`
- The scope `System`: the code path exists, and no test uses it

The template passes its tests against a fake host.
No test ran it against podman, systemd, `systemd-creds`, or a database server.
Before the first release of a new ctl binary, do these steps on a test host:

1. Run `bash reference/check-host.sh`, with one `CONTAINER ENGINE` pair for each database.
2. Run `init`, `update`, and `rollback`.
3. Run `backup`, change the data, and run `restore`.
4. Run `uninstall --purge`.

## 16. Documentation

Each ctl binary has a section in the `README.md` of the project, or its own README, in the structure of the scraibe standard.
Load the scuq-scraibe skill before you write it.

The text gives:

- The steps to install the binary, with the checksum check
- All commands and flags, with the default values
- The exit codes
- The files and directories that the binary writes
- Each secret, its purpose, and who sets it
- The limit of the secret store that section 8 states
- The steps to make the backup key, to make a backup, and to build a lost host again
- The steps to update, to go back, and to remove the service

## 17. Review checklist

Check every item before you finish.

- `bash build.sh` passes, and each binary shows `CGO_ENABLED=0`.
- `staticcheck ./...` shows no finding.
- `version` prints only the version, and `help` exits with 0.
- Each usage error exits with 2, and each other error with 1.
- The usage text has each command and each flag that the code has, and no other.
- Progress goes to standard error, and data to standard output.
- A second `init` ends with `result: unchanged` and starts nothing.
- Each unit file has only image references with a digest, no `${`, and no secret.
- Each image reference in the defaults has a registry host.
- No secret is a flag value, an argument, or text in a file.
- Each file write uses `ctlkit.WriteFile`.
- Each command that changes the host takes the lock and checks the user.
- Each error before the first write ends with `Nothing changed`.
- `update` puts the image from before back when the health request fails.
- `status` and `doctor` exit with 1 on a failure.
- Each command that destroys data has the confirmation.
- The store key is not a text file on a host where `systemd-creds` works.
- A backup has no secret and no data as text, and `restore` changes nothing before the archive is checked.
- No database password is an argument on the host.
- Each call that leaves the process goes through `ctlkit.Env` with a context.
- The tests of section 13 exist and need no network.
- The README lists each command, flag, exit code, file, and secret.
