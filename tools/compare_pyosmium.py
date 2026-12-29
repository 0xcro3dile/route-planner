#!/usr/bin/env python3
"""Compares the map file parser with pyosmium.

Install once:  pip install osmium
Run:           python3 tools/compare_pyosmium.py path/to/map.osm.pbf
"""
import subprocess
import sys
from pathlib import Path

import osmium


class Counter(osmium.SimpleHandler):
    def __init__(self):
        super().__init__()
        self.nodes = self.ways = self.relations = 0
        self.tags = self.tag_bytes = 0
        self.refs = self.members = 0
        self.id_sum = self.ref_sum = self.member_sum = 0
        self.lat_sum = self.lon_sum = 0

    def object(self, o):
        self.id_sum += o.id
        for key, value in o.tags:
            self.tags += 1
            self.tag_bytes += len(key.encode()) + len(value.encode())

    def node(self, n):
        self.nodes += 1
        self.object(n)
        # x and y are whole numbers in units of 0.0000001 degrees
        self.lat_sum += n.location.y
        self.lon_sum += n.location.x

    def way(self, w):
        self.ways += 1
        self.object(w)
        for ref in w.nodes:
            self.refs += 1
            self.ref_sum += ref.ref

    def relation(self, r):
        self.relations += 1
        self.object(r)
        for member in r.members:
            self.members += 1
            self.member_sum += member.ref


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    path = Path(sys.argv[1]).resolve()
    project = Path(__file__).resolve().parent.parent
    output = subprocess.run(
        ["go", "run", ".", "count", str(path)], cwd=project, check=True, capture_output=True, text=True
    ).stdout
    ours = {name: int(value) for name, value in (line.split() for line in output.splitlines())}

    counter = Counter()
    counter.apply_file(str(path))
    theirs = vars(counter)

    same = ours == theirs
    print(f"{'':<12}{'this project':>24}{'pyosmium':>24}")
    for name in theirs:
        mark = "" if ours.get(name) == theirs[name] else "   DIFFERENT"
        print(f"{name:<12}{ours.get(name, '-'):>24}{theirs[name]:>24}{mark}")
    print("Everything is the same." if same else "There are differences.")
    sys.exit(0 if same else 1)


if __name__ == "__main__":
    main()
