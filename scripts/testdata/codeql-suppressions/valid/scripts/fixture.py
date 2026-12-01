from pathlib import Path


def write_env(path: Path, text: str) -> None:
    # codeql[py/clear-text-storage-sensitive-data] Fixture text for the verifier self-test; no sensitive value reaches it.
    path.write_text(text)
    path.chmod(0o600)  # noqa: S103
