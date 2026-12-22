# Security

TidyNAS reads and moves files on a NAS, so security problems matter a lot.

## Reporting a problem

Please **don't open a public issue** for a security problem. Report it privately on GitHub instead: [Report a vulnerability](https://github.com/Schoaf/TidyNAS/security/advisories/new).

Describe what an attacker could do, and how to reproduce it, with the version of TidyNAS and DSM. Once a fix is released, the problem is published, with credit to you if you like.

## Supported versions

Only the latest release gets fixes. Package Center offers it as an update.

## How TidyNAS is protected

- It opens no port. DSM passes every request through, and only signed-in members of the administrators group get an answer.
- It runs as its own system user, which can only open the shared folders an administrator allowed.
- Files are moved to a quarantine inside the same shared folder, never deleted directly. Apart from TidyNAS, only administrators can open the quarantine, over SSH.
