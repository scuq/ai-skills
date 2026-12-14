# Comparison of nine ctl binaries

## BLUF

This file compares nine ctl binaries and gives the source of each rule in the scuq-ctl skill.
Seven of them install containers on a host, one is an admin client, and one is a pipeline controller.
The seven share most ideas, but no two agree on settings, secrets, and update.
All facts come from a read of the source code. No tool ran.
Read the table of decisions before you change a rule in `SKILL.md`.

## The tools

| Tool | Project | Kind | Lines of Go, without tests |
|---|---|---|---|
| chalkctl | chalk | Deployment ctl, root, Quadlet | about 7300 |
| ftctl | flamethrower | Deployment ctl, root, Quadlet | about 3900 |
| vudctl | vud | Deployment ctl, rootless, `podman run` or `docker run` | about 4100 |
| brosmsctl | brosms | Deployment ctl, rootless, `podman run` or `docker run` | about 2900 |
| ztctl | zeppelintower | Deployment ctl, rootless, `podman run` or `docker run` | about 2200 |
| dspctl | dsp | Deployment ctl, rootless, Quadlet pod | about 1300 |
| ai-vudctl | ai-vud | Deployment ctl, rootless, one systemd user unit | about 1700 |
| dirctl | dirsrv | Admin client for a directory server, in the image | about 2200 |
| as3ctl | as3-controller | Pipeline controller for a load balancer, in CI jobs | about 650, and about 3700 in 11 packages |

The code shows two families.
ftctl comes from chalkctl: root, Quadlet, embedded templates, a `KEY=value` config file, a digest pin, and a rollback.
brosmsctl and ztctl come from vudctl: rootless, direct container commands, a settings file, state words, and a self-update from GitLab.
dspctl and ai-vudctl each mix both families.
The same code exists in three or more copies: the secret package, the GitLab tag and package client, the `Runner` type, and the `step` function.

## Features of the deployment tools

| Feature | chalkctl | ftctl | vudctl | brosmsctl | ztctl | dspctl | ai-vudctl |
|---|---|---|---|---|---|---|---|
| User | root | root | user | user | user | user, refuses root | user, refuses root |
| Runtime | podman Quadlet | podman Quadlet | podman or docker `run` | podman or docker `run` | podman or docker `run` | podman Quadlet pod | systemd user unit, podman or docker |
| Unit source | embedded templates | embedded templates | Go strings | Go strings | argument lists | Go strings | embedded template |
| Settings format | `KEY=value` and an env file | `KEY=value` and JSON | YAML | JSON | YAML | YAML | YAML, changed by a line editor |
| Second `init` | refused without `--force` | refused without `--force` | safe, `kept` steps | safe, `kept` steps | safe, hash of each container | safe, text compare of each unit | refused without `--force` |
| Image pin | digest, application only | digest, all images | tag | tag | tag | tag | tag |
| Registry | public, anonymous | internal, manual login | internal, login from the store | internal, login from the store | internal, login from the store | internal, login on request | manual login |
| Image check | cosign, of the tag | none | version label | version label | version label | none | version label, flags of the tool in the image |
| Secrets on the host | one env file, plain text, 0600 | JSON and a unit, plain text | AES-GCM files, passphrase next to them | AES-GCM files and a plain env file | plain files, 0600 | podman secrets | AES-GCM files, passphrase next to them |
| Secret input | generated, flags | generated, flags | standard input | standard input | standard input | generated, files | file, environment, prompt, or a flag |
| Update of the service | digest, health request, rollback | digest, health request, rollback | new tag, no rollback | new tag, no rollback | new tag, no rollback | `install --version` | new tag, no rollback |
| Update of the binary | none | none | GitLab packages, checksum, handoff | GitLab packages, checksum, handoff | GitLab packages, checksum, handoff | none | GitLab packages, checksum |
| Release source | GitHub releases, signed | GitLab release links | GitLab generic packages | GitLab generic packages | GitLab generic packages | in the image only | GitLab generic packages |
| Backup and restore | encrypted archive, one transaction | none | dump, one transaction | file copy with rollback | none | none | not applicable |
| `status` exit code on a failure | 0 | 0 | no `status` | 0 | 1 | 1, with `--json` | 0 |
| `doctor` | none | yes, exit code 1 | none | none | checks in `init` | checks in `init` | yes, in a second binary |
| `logs`, `up`, `down` | `up`, `down` | all | none | none | `up` | none | all |
| `uninstall` | part, through `down --purge` | part, through `down --purge-*` | none | none | none | none | yes, in levels |
| Confirmation | type the domain, `--yes` | type the domain, `--yes` | none | `--force` on `restore` | none | none | `y/N`, `--yes` |
| Lock | none | none | none | none | none | none | none |
| Exit code 2 for usage | no | yes | yes, typed error | yes, typed error | yes, typed error | yes, typed error | yes, by error text |
| Progress stream | standard output | standard output | standard error | standard error | standard error | standard output | standard output |
| Result line for automation | none | none | none | none | none | `result: changed` | none |
| TLS | Caddy, ACME HTTP-01 | Caddy, internal CA, ACME, or files | Caddy, ACME DNS-01 | Caddy, ACME DNS-01 | in the server | checks and imports files | none |
| Test seam | script in place of podman | injected functions | `Runner` and `Streamer` | `Runner` and `Streamer` | `Runner` and `Streamer` | `Env` struct | `Env` struct |

All seven use the `flag` package, build a static binary for two architectures, and have no color output.
None has a lock, a dry run of `init`, or a way to move images without a registry.
None stores a secret of the host in GitHub or GitLab.

## The two other kinds

dirctl is a client for a directory server and installs nothing.
It gives the best command-line base.
`Main` returns the exit code, a usage error has its own type, and a flag can follow a positional argument.
The bind password comes from a file or a prompt.
It builds with vendored modules and no network.

as3ctl runs only in pipeline jobs.
It gives the best safety design.
`deploy` compares the hashes of the plan again and changes nothing when one target differs.
`plan` refuses to remove a whole tenant.
It is the only tool that reads its credentials from OpenBao, with AppRole or a JWT, and revokes the token after the read.
Its HTTP client has no option to skip the certificate check and limits the response size.

## Decisions and their sources

| Rule in `SKILL.md` | Source | Reason |
|---|---|---|
| `Main` returns the exit code, typed usage error, flags after positionals | dirctl, vudctl | chalkctl has a comment about `restore FILE --yes`, which left `--yes` unset without a message. ai-vudctl finds usage errors by error text. |
| State words, progress on standard error | vudctl family | A script can read standard output. `changed` is new: vudctl writes `created` for a changed setting. |
| `result: changed` line, `status --json` | dspctl | dspctl is the only tool that an automation tool can run without a parser for prose. |
| `init` is safe to run again, no `--force` | vudctl, ztctl, dspctl | chalkctl, ftctl, and ai-vudctl refuse a second run, then write all files again and keep backup copies that no command removes. |
| Quadlet, rootless by default | dspctl, chalkctl, ftctl | The `run` family needs `podman-restart.service` for a reboot, and each tool builds its own container compare. systemd gives the start order, the restart, and the journal. |
| No docker | all | Three tools support docker, and their tests and documents use podman. |
| Embedded templates, error on a missing key, no `${` | chalkctl, ftctl | Both have a test that refuses `${` after Quadlet gave an empty value without an error. |
| Unit file without a secret | dspctl | chalkctl and ftctl each need a unit with mode 0600 because a secret is in it. |
| Digest pin in the unit, pin record in `state.json` | chalkctl, ftctl | A tag can move between a check and a restart. The pin also gives the rollback target. |
| Pin for all images | ftctl | chalkctl pins only the application, and its `update` never changes a sidecar. |
| `init` does not follow a moving tag | new | It keeps `init` safe to run again. `update` follows the tag, so a moving tag gets new images. |
| Full image reference | vudctl, ztctl | podman on an enterprise Linux host refuses a short name without a terminal. |
| Login from the store, own auth file | vudctl, brosmsctl, ztctl | The default auth file of podman does not survive a reboot. |
| Version label check | vudctl family | It stops an image whose tag exists before the pipeline finished. |
| One YAML settings file, only typed flags change it | vudctl, ztctl, dspctl | chalkctl keeps one value in two files and changes both by hand. Its own guide lists eight places to change for one new setting. |
| Unknown key is a warning | chalkctl, ftctl | An older binary can read the file of a newer one. |
| `WriteFile` with a rename and a mode | ftctl, ztctl | ftctl has a comment: a unit with mode 0600 became readable by all at the second `init`. |
| Secret only from standard input, a file, or a prompt | vudctl, ztctl, dirctl | Arguments are visible to all local users. |
| age secret store | new | Four tools copy one custom AES-GCM format. age is a public format with a command-line tool, and the scuq-nagios-plugin skill uses it. An X25519 identity needs no slow key derivation. |
| Store key encrypted by `systemd-creds` | new | Three tools keep the passphrase as text next to the secrets, so one copy of the directory has both. The vudctl family already reads `$CREDENTIALS_DIRECTORY`, which stays the first source. |
| `secret rekey` | ai-vud | The library of vudctl and brosmsctl can do it, and no command gives it to the operator. |
| podman secret, mounted as a file | dspctl | No secret in a unit, an env file, or an argument. |
| Fingerprint label on the podman secret | new | dspctl removes and makes each secret again or keeps a hash in the settings. The label lets a second run compare without a read. |
| Hexadecimal generated secrets | ftctl, ztctl | ftctl has a comment: `/`, `+`, and `=` each break one of three places. |
| OpenBao for a pipeline controller | as3ctl | The credentials of the target do not lie in the forge. |
| Host checks before the first write, all failures in one report | dspctl, ai-vudctl | ai-vudctl has a comment: a host without cgroup delegation failed each run after `init` said all is well. |
| State saved before the first start | ftctl | A failed start leaves a host that `status` can read. |
| Health request after each start | all with a rollback | brosmsctl has a comment: a container in a restart loop also runs. |
| Rollback in `update` | chalkctl, ftctl | The three tools with a self-update have none. |
| A `rollback` command that works | new | chalkctl stores the digest from before and has only a stub. |
| Self-update with a checksum and a handoff | vudctl family | The handoff gives the service the unit files of the new version. |
| Old binary kept as `.prev` | new | The vudctl family keeps no copy. |
| Tags through `info/refs` | vudctl family | A deploy token cannot have the scope `read_api`. The same request works on GitHub. |
| GitHub as a release source | new | chalkctl publishes on GitHub and has no self-update. |
| `GOAMD64=v1` | ztctl | One release needed a newer processor level and could not start to replace itself. |
| `status` and `doctor` exit with 1 | ztctl, dspctl, ftctl | Monitoring can use the commands. |
| A command that corrects the problem, in each check | dspctl, ai-vudctl | The operator sees all work for the administrator in one run. |
| Typed name before data is destroyed, `--yes`, refusal without a terminal | chalkctl, ftctl, ai-vudctl | chalkctl reads the expected answer from the prompt text. The template gives it as a value. |
| Backup encrypted to a public key | new | chalkctl uses a password, which a timer cannot type. With a public key, the host makes a backup without a person and cannot open one. |
| Manifest with a SHA-256 for each file, full check before the first change | chalkctl | Its archive format finds a cut or changed file. |
| Secret values in the backup, not the store key | chalkctl | Its `restore` carries only the keys that the data needs. The store key cannot leave a host that has `systemd-creds`. |
| Backup of the data from before a restore | brosmsctl | Its `restore` keeps the old database and puts it back on a failure. |
| Dump with the tools in the container | vudctl | The tool version matches the server, and the host needs no client. |
| Database password through a file in the container | ftctl, new | ftctl expands credentials in a shell in the container. vudctl has a password as an argument. |
| Backup before `update`, newest three kept | vudctl, brosmsctl | Both make one. vudctl keeps all dumps in the current directory. |
| Lock | new | No tool has one, and two have an update timer. |
| One `Env` struct | dspctl, ai-vudctl | It covers time, sleep, HTTP, and the user ID. The `Runner` type of the vudctl family covers only commands. |
| A release from a version tag | ai-vud, chalk | Simple, and the same on both forges. vud and zeppelintower make the tag in the pipeline from a release commit, to build each release one time. That flow is a valid choice for a GitLab project. |

## Parts that only one tool has

These parts are not in the template.
Take them from the named tool when a project needs them.

| Part | Tool | Where |
|---|---|---|
| Maintenance mode through the proxy | chalkctl | `maint.go` |
| Keyless cosign check | chalkctl | `verify.go` |
| Image update for a database with a compatibility check | vudctl | `imageupdate.go` |
| Database diagnosis commands | vudctl | `pgdiag.go` |
| Proxy container with ACME DNS-01 | vudctl, brosmsctl | `proxy.go` |
| Check of a certificate, its key, and its chain | dspctl | `tlsfiles.go` |
| Check of `${NAME}` references against an env file | brosmsctl | `secret.go`, `checkEnv` |
| Join with a token from the service | ai-vudctl | `join.go` |
| Image build on the host from an embedded Containerfile | ai-vudctl | package `image` |
| Table of settings with types for `show` and `set` commands | dirctl | `policy.go` |
| Plan and deploy bound by hashes | as3ctl | `main.go`, `checkPlacement` |
| OpenBao client | as3ctl | package `bao` |
