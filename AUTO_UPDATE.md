# Auto-update

The desktop app checks the latest GitHub release when it starts. If a newer version has a download for this system, it shows **Update now**, which downloads it, replaces the app and restarts it.

Releases are built by GitHub Actions (`.github/workflows/build-windows.yml`) on every push to `feature/ai-studio`. To build again, push a new commit. Re-running an old run builds that run's old commit.
