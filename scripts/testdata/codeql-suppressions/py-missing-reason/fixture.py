def write_env(path, text):
    # CodeQL[py/clear-text-storage-sensitive-data]
    path.write_text(text)
