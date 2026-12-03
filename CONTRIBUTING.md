# Contributing

Thanks for your interest in contributing to weftplane-studio.

## Trunk-based development

- `main` is the single integration branch and is kept releasable at all times.
- Work lands via short-lived branches or direct commits to `main`; release tags are `vX.Y.Z`.
- `release-0.x` branches are cut at beta; `main` is trunk.

## Conventional Commits (required)

All commit subjects MUST follow [Conventional Commits](https://www.conventionalcommits.org/):

```
<type>(<optional scope>)!: <subject>
```

Allowed types: `feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `ci`, `build`, `perf`, `revert`. This is enforced by CI.

## DCO sign-off (required)

All commits MUST carry a `Signed-off-by:` line certifying that you wrote the change or have the right to submit it under the [Developer Certificate of Origin](https://developercertificate.org/). Use:

```
git commit -s
```

## License

This project is licensed under [Apache-2.0](LICENSE). By contributing, you agree that your contributions are licensed under the Apache License 2.0.
