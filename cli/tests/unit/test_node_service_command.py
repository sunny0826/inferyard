from inferyard.node.service_probe import display_command


def test_display_command_withholds_argv_carrying_credentials():
    argv = ["llama-server", "-m", "/m.gguf", "--port", "8080"]
    assert display_command(argv) == argv
    for secret in (
        ["--api-key", "x"],
        ["--hf-token=x"],
        ["-m", "https://u:p@host/m.gguf"],
        ["-mu", "http://[::1/m.gguf"],
    ):
        assert display_command(["llama-server", *secret]) is None
