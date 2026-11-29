## Summary

<!--
What changes for someone running fft, and why. Name the commands, flags or
operations it touches. Link the issue it closes: "Closes #123".
-->

## Test plan

<!--
What you ran and what you checked by hand. Name the specs that prove the change:
a command spec asserts on the request that went over the wire, the stdout table
and the exit code.
-->

- [ ] `make test`
- [ ] `make lint` reports 0 issues
- [ ] `make generate` and `make docs` leave no diff

## Checklist

- [ ] A `.changeset/*.md` written for a CLI user, or the `no-changeset` label if nothing a user of fft sees changes
- [ ] A bug fix comes with a regression spec that fails before the fix and passes after it
- [ ] A new or renamed curated command is documented in `internal/skill/assets/` (`SKILL.md` and its `description`, `references/commands.md`)
- [ ] A new POST operation is classified as a read or a write (`internal/api/access.go`)
- [ ] No base URL, project id, username, email or real entity id from a live tenant appears in this PR, its commits or its code
