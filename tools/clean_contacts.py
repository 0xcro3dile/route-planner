#!/usr/bin/env python3
"""Counts the contact details in a map file, or makes a copy of the file without them.

These tags are contact details: phone, mobile, fax, email, website and everything that starts
with "contact:". All other tags, points, roads and relations stay as they are.

Install once:  pip install osmium
Count:         python3 tools/clean_contacts.py map.osm.pbf
Clean:         python3 tools/clean_contacts.py map.osm.pbf cleaned.osm.pbf
"""
import sys
from collections import Counter
from pathlib import Path

import osmium

NAMES = {"phone", "mobile", "fax", "email", "website"}


def is_contact(key):
    return key in NAMES or key.startswith("contact:")


def scan(source, writer=None):
    """Counts the contact tags. If there is a writer, it gets every object without these tags."""
    found = Counter()
    objects = osmium.FileProcessor(source).with_filter(osmium.filter.EmptyTagFilter())
    if writer:
        objects.handler_for_filtered(writer)  # Objects without any tag go straight into the copy
    for o in objects:
        contacts = [tag.k for tag in o.tags if is_contact(tag.k)]
        found.update(contacts)
        if writer:
            writer.add(o.replace(tags=[tag for tag in o.tags if not is_contact(tag.k)]) if contacts else o)
    return found


def main():
    if len(sys.argv) not in (2, 3):
        sys.exit(__doc__)
    source = sys.argv[1]
    if len(sys.argv) == 2:
        found = scan(source)
    else:
        target = Path(sys.argv[2])
        if target.exists():
            sys.exit(f"{target} already exists. Choose another name or delete it first.")
        header = osmium.io.Reader(source, osmium.osm.osm_entity_bits.NOTHING).header()
        with osmium.SimpleWriter(str(target), header=header) as writer:
            found = scan(source, writer)
    for key, count in sorted(found.items(), key=lambda item: (-item[1], item[0])):
        print(f"{key:24}{count:10}")
    print(f"{'Removed' if len(sys.argv) == 3 else 'Contact tags':24}{found.total():10}")


if __name__ == "__main__":
    main()
