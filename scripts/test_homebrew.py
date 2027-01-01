import tempfile
import unittest
from pathlib import Path

from homebrew import render


class FormulaTest(unittest.TestCase):
    def test_release(self):
        files = [
            f"{name}_{platform}_{arch}.tar.gz"
            for name in ("stackit", "stackit-server")
            for platform in ("Darwin", "Linux")
            for arch in ("x86_64", "arm64")
        ]
        rows = [f"{i:064x}  {name}" for i, name in enumerate(files)]
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            for bad in (rows[:-1], rows + rows[:1], rows[:-1] + ["bad  " + files[-1]]):
                with self.assertRaises(ValueError):
                    render("v1.2.3", "\n".join(bad), directory)
                self.assertFalse(list(directory.iterdir()))
            render("v1.2.3", "\n".join(rows), directory)
            for name in ("stackit", "stackit-server"):
                text = (directory / f"{name}.rb").read_text()
                self.assertEqual(text.count("sha256"), 4)
                self.assertEqual('=> "st"' in text, name == "stackit")
                for i, filename in enumerate(files):
                    if filename.startswith(name + "_"):
                        self.assertIn(f'/v1.2.3/{filename}"\n      sha256 "{i:064x}"', text)


if __name__ == "__main__":
    unittest.main()
