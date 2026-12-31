"""Check the prepared restack model and replay its counterexamples against Git."""

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import urllib.request

HERE = Path(__file__).resolve().parent
JAVA = "java@temurin-21.0.11+10.0.LTS"
URL = "https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar"
SHA256 = "31fe0a81bb10c68f42b1a3fbfb9b3134122e866bfe6191869291b4d41a55191c"


def tools():
    cache = Path(os.getenv("XDG_CACHE_HOME", Path.home() / ".cache")) / "stackit/formal"
    jar = cache / (SHA256 + ".jar")
    try:
        cache.mkdir(parents=True, exist_ok=True)
        if not jar.exists():
            with urllib.request.urlopen(URL, timeout=60) as response:
                data = response.read()
            if hashlib.sha256(data).hexdigest() != SHA256:
                sys.exit("Wrong TLC download checksum")
            with tempfile.NamedTemporaryFile(dir=cache, delete=False) as tmp:
                tmp.write(data)
            os.replace(tmp.name, jar)
        if hashlib.sha256(jar.read_bytes()).hexdigest() != SHA256:
            sys.exit(f"Wrong TLC checksum in {jar}")
        subprocess.run(["mise", "install", "--quiet", JAVA], check=True)
        home = subprocess.check_output(["mise", "where", JAVA], text=True).strip()
    except (OSError, subprocess.CalledProcessError) as error:
        print(error, file=sys.stderr)
        sys.exit(75)  # Trib can retry unavailable tools.
    return [str(Path(home) / "bin/java"), "-Xmx512m", "-XX:+UseParallelGC",
            "-cp", str(jar.resolve()), "tlc2.TLC", "-workers", "1", "-fp", "0", "-seed", "1"]


BLOBS = "TestValidatedRestackBatchesBlobsAndChecksRefs"
SAVE = "TestSaveDuringPreparedRestack"


def fixture(edges):
    """Only accept interruptions the Go runner can inject at the same point."""
    edges = sorted(edges, key=lambda edge: edge[0][0])
    for i, (before, _, after) in enumerate(edges, 1):
        if before[0] != i or after[0] != i + 1 or (i > 1 and edges[i-2][2] != before):
            raise ValueError("expected a linear counterexample")
    actions = [edge[1]["name"] for edge in edges]
    print(" -> ".join(actions), flush=True)
    start = ["Preflight", "Inspect"]
    publish = start + ["PublishA", "Recheck", "PublishB"]
    if actions == ["CommitC", *publish, "Checkout", "PublishC"]:
        return BLOBS + "/late_commit"
    if actions == start + ["EditMetadataA", "PublishA"]:
        return BLOBS + "/metadata_moved"
    if actions == ["EditMetadataA", *start, "PublishA"]:
        return BLOBS + "/late_metadata"
    if actions == start + ["PublishA", "SaveB", "Recheck", "PublishB"]:
        return SAVE + "/after_parent"
    if actions == start + ["SaveB", "PublishA", "Recheck", "PublishB"]:
        return SAVE + "/after_inspection"
    if actions == publish + ["SaveB", "Checkout"]:
        return SAVE + ("/incoming_tracked" if edges[0][0][1]["conflict"] else "/after_publication")
    raise ValueError(f"cannot reproduce this schedule in Go: {actions}")


def check(tlc, fault, expected=None, traces=None):
    model = "Restack" if traces is None else "Replay"
    print(model, fault, expected or "", flush=True)
    config = (HERE / f"{model}.cfg").read_text()
    if traces is None:
        config += f'\nCONSTANT Fault = "{fault}"\n'
    if expected == "NoSuccessYet":
        config += "INVARIANT NoSuccessYet\n"
    with tempfile.TemporaryDirectory() as tmp:
        shutil.copy(HERE / "Restack.tla", tmp)
        if traces is not None:
            shutil.copy(HERE / "Replay.tla", tmp)
            Path(tmp, "traces.json").write_text(json.dumps(traces))
        Path(tmp, f"{model}.cfg").write_text(config)
        result = subprocess.run([*tlc, "-dumpTrace", "json", "trace.json", model],
                                cwd=tmp, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if expected:
            ok = result.returncode == 12 and f"Invariant {expected} is violated." in result.stdout
        else:
            ok = result.returncode == 0 and "No error has been found" in result.stdout
        if not ok:
            sys.exit(result.stdout)
        for line in result.stdout.splitlines():
            if "distinct states found" in line:
                print(line)
        if expected and expected != "NoSuccessYet" and traces is None:
            return fixture(json.loads(Path(tmp, "trace.json").read_text())["counterexample"]["action"])


def replay(tlc, cases):
    # Check the individual pass events. Go exits successfully for an empty
    # selection, including when someone has renamed or skipped a fixture.
    print("Checking " + ", ".join(sorted(cases)), flush=True)
    result = subprocess.run(["go", "test", "-count=1", "-json", "./internal/engine",
                             "-run", f"^({BLOBS}|{SAVE})$"],
                            cwd=HERE.parent, text=True, stdout=subprocess.PIPE)
    events = [json.loads(line) for line in result.stdout.splitlines()]
    missing = cases - {e.get("Test") for e in events if e["Action"] == "pass"}
    if result.returncode or missing:
        print("".join(e.get("Output", "") for e in events))
        sys.exit(f"Go replay failed, missing passes: {sorted(missing)}")

    traces = {}
    for event in events:
        _, marker, data = event.get("Output", "").partition("restack-trace ")
        if marker:
            traces[event["Test"]] = json.loads(data)
    saves = {e["Test"] for e in events if e.get("Test", "").startswith(SAVE + "/")}
    if traces.keys() != saves or not saves:
        sys.exit("Expected a trace for every worktree schedule")
    check(tlc, "match", traces=list(traces.values()))
    # A held parent cannot have a published child. Corrupt the observed
    # order separately from the final refs to exercise both checks.
    held = traces[SAVE + "/after_parent"]
    check(tlc, "unexpected child", "Allowed", [dict(held, events=held["events"] + ["c"])])
    check(tlc, "lost edit", "Allowed", [dict(held, draft=False)])


if __name__ == "__main__":
    tlc = tools()
    check(tlc, "none")
    check(tlc, "none", "NoSuccessYet")
    replay(tlc, {
        check(tlc, "lateTip", "KeepCommit"),
        check(tlc, "noLease", "KeepMetadata"),
        check(tlc, "noRecheck", "HoldDirty"),
        check(tlc, "hardReset", "KeepSave"),
    })
