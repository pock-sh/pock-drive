"""Child entrypoint: ``python -m drive_worker.preview '<request json>'``."""

import sys

from .render import main

sys.exit(main(sys.argv))
