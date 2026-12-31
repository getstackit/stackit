"""Record the tutorials in isolated repositories or replay them without writing assets."""

import argparse
import hashlib
import os
import shutil
import subprocess
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from tempfile import TemporaryDirectory

here = Path(__file__).resolve().parent
assets = here.parent / "src/assets/demos"
scenes = ("create", "review", "preview", "readme")


def render(name, root):
    repo = root / name
    repo.mkdir()
    # Keep VHS frames on the same temporary volume as the recording.
    env = dict(PATH=f"{root}:{os.environ['PATH']}", HOME=str(repo.parent / f"home-{name}"), TMPDIR=str(root),
               GIT_CONFIG_NOSYSTEM="1", STACKIT_NO_LOGGING="1", LANG="C.UTF-8",
               GIT_AUTHOR_DATE="2026-01-12T12:00:00Z", GIT_COMMITTER_DATE="2026-01-12T12:00:00Z")
    Path(env["HOME"]).mkdir()

    def run(*args):
        subprocess.run(args, cwd=repo, env=env, check=True, timeout=60,
                       stdout=subprocess.DEVNULL)

    run("git", "init", "-q", "-b", "main")
    run("git", "config", "user.name", "Taylor")
    run("git", "config", "user.email", "taylor@example.com")
    run("git", "commit", "--allow-empty", "-m", "Initial commit")
    run("stackit", "init", "--trunk", "main", "--no-interactive")
    for file, text, branch, message in [
        ("api.txt", "GET /cart", "cart-api", "Add cart API"),
        ("ui.txt", "Show cart", "cart-ui", "Show cart"),
    ]:
        (repo / file).write_text(text + "\n")
        if name != "create":
            run("git", "add", file)
            run("stackit", "create", branch, "-m", message)

    extensions = ("gif",) if name == "readme" else ("mp4", "png")
    if name == "readme":
        shutil.copyfile(here / "chapters.sh", root / "chapters.sh")
    tape = f'Output "{name}.{extensions[0]}"\n' + (here / "setup.tape").read_text()
    tape += (here / f"{name}.tape").read_text()
    if "png" in extensions:
        tape += f'Screenshot "{name}.png"\n'
    # Keep the tape and chapter helper out of the checkout used by modify -a.
    script = root / f"{name}.tape"
    script.write_text(tape)
    run("vhs", "validate", script)
    run("vhs", "-q", script)
    run("git", "merge-base", "--is-ancestor", "cart-api", "cart-ui")
    if name in ("review", "readme"):
        for branch in ("cart-api", "cart-ui"):
            run("git", "grep", "-q", "GET /cart/items", branch, "--", "api.txt")
    return [repo / f"{name}.{ext}" for ext in extensions]


def digest(path):
    return f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.name}\n"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    for tool in ("vhs", "ffmpeg"):
        if not shutil.which(tool):
            raise SystemExit(f"Missing {tool}. Run mise install and mise run check:vhs")
    with TemporaryDirectory() as temp:
        root = Path(temp)
        subprocess.run(["go", "build", "-o", root / "stackit", "./apps/cli"],
                       cwd=here.parents[1], check=True)
        with ThreadPoolExecutor(max_workers=len(scenes)) as pool:
            outputs = list(pool.map(lambda name: render(name, root), scenes))

        files = sorted(here.glob("*.tape")) + [here / "chapters.sh", Path(__file__)]
        for output in outputs:
            for file in output:
                if not file.stat().st_size:
                    raise SystemExit(f"Empty VHS output {file}")
                if not args.check:
                    assets.mkdir(parents=True, exist_ok=True)
                    shutil.copyfile(file, assets / file.name)
                files.append(assets / file.name)
        # Video timing and encoders vary across hosts. Verify the published
        # inputs and outputs together instead of comparing fresh video bytes.
        manifest = here / "recordings.sha256"
        hashes = "".join(map(digest, files))
        if args.check:
            if manifest.read_text() != hashes:
                raise SystemExit("VHS sources or assets changed. Run mise run docs:record")
        else:
            manifest.write_text(hashes)
        print("VHS demos passed", ", ".join(scenes))
