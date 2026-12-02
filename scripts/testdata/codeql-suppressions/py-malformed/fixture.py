def write_env(path, text):
    # codeql[py/clear-text-storage-sensitive-data Fixture text.
    path.write_text(text)
