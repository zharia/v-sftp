# Branching and Workstream Policy

This repository uses a deliberately small, workstream-oriented branch structure. Do not create short-lived branches for individual tasks.

## Permanent branches

- `main` is the stable, releasable branch. Only completed, verified work is promoted here from `development`.
- `development` is the general integration branch. Routine maintenance, small fixes, documentation, refactoring, and work that does not belong to a defined workstream are performed directly here.

## Defined workstreams

- Sustained, coherent bodies of work may use a branch named `workstream/<name>`.
- A workstream must have a clear scope and be recorded in [WORKSTREAMS.md](WORKSTREAMS.md) before its branch is created.
- Create a workstream branch from `development`, not from `main` or another workstream.
- Keep using the existing branch for that workstream. Do not create another branch for each task, subtask, milestone, bug, or experiment within it.
- When the workstream is complete, integrate it into the designated integration branch, verify the integrated result, and retire or clearly mark the workstream branch as complete. Promotion to `main` requires the applicable checks and release policy.
- Reopen or continue a workstream by reusing its existing branch when practical; do not create a duplicate branch for the same scope.

## Prohibited branch patterns

Do not create ad hoc branches such as:

- `feature/*`
- `fix/*` or `bugfix/*`
- `experiment/*`
- `task/*`
- `patch/*`

These names encourage branch proliferation and are not part of this repository's workflow. A task that is not a defined workstream belongs on `development`.

## Integration flow

```text
main
  ^ release promotion
  |
development <---- workstream/<defined-name>
```

Workstreams are integrated into `development`. Releases are promoted from `development` to `main`. Do not merge unfinished work directly into `main`.

## Branch hygiene

- Keep only the two permanent branches and the minimum number of currently active, documented workstreams.
- Do not create parallel branches for overlapping scopes.
- Retire completed or abandoned workstream branches after their changes have been integrated or explicitly discarded.
- Do not leave temporary branches behind after a workstream ends.
- Before creating a branch, check whether the work belongs on `development` or an existing workstream.

This policy takes precedence over ad hoc branching conventions in individual commits or task notes.
