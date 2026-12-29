#!/usr/bin/env python3
"""Counts the contact details in a map file, or makes a copy of the file without them.

These tags are contact details:
  - phone, mobile, fax, email, website and everything that starts with "contact:", except addresses
  - phone, mobile, fax and email tags with other names, for example operator:phone
  - every other tag with a phone number or an email address in its text, for example a description
All other tags, points, roads and relations stay as they are.

Install once:  pip install osmium
Count:         python3 tools/clean_contacts.py map.osm.pbf
Clean:         python3 tools/clean_contacts.py map.osm.pbf cleaned.osm.pbf
"""
import re
import sys
from collections import Counter
from functools import lru_cache
from pathlib import Path

import osmium

NAMES = {"phone", "mobile", "fax", "email", "website"}
ADDRESS = re.compile(r"contact:(?:street|housenumber|housename|postcode|city|suburb|place|country|address)$")
OTHER_NAMES = re.compile(r"(?:^|[:_])(?:(?:tele)?phone|mobile|(?:tele)?fax|e?mail|sms|whatsapp)(?:[:_]|$)")
CODES = re.compile(r"(?:^|[:_])(?:ref|gtfs)(?:[:_]|$)|^(?:de|openGeoDB):")  # Long numbers, but no phones

ONLY_NUMBER = re.compile(r"[\d\s+/().;,-]{3,}$")
LINK = re.compile(r"https?://[^\s;,<>\"]+")
CHAT_LINK = re.compile(r"(?:wa\.me/|[?&]phone=)\+?\d{8}")
EMAIL = re.compile(r"[\w.+-]+\s?(?:@|\(at\)|\[at\])\s?[\w-]+(?:\.[\w-]+)*\.[a-z]{2,}", re.I)
PHONE = re.compile(
    r"""
    (?:\+|(?<![\w.,/-])00)[1-9]\d{0,2}(?:[ /()-]*\d){7}                            # +49 7131 123456
    | (?<![\w.,/-])0[ ]?(?:30|40|69|89|[1-9]\d(?:[ ]?\d){1,3})[ ]?[ /()–-][ ]?\d(?:[ /-]?\d){2}  # 07131/123456
    | (?<![\w.,/-])0[1-9]\d{8,10}(?!\d)                                          # 07131123456
    | \b(?:tele)?(?:fon|phone|fax)\b[^\w+(]*\(?\d(?:[ ./()-]*\d){3}               # Telefon: 12345
    | \b(?:tel|handy|mobil)\b[^\w+(]*\(?\d(?:[ ./()-]*\d){3}                     # Tel. 12345
    """,
    re.I | re.X,
)
MAYBE = re.compile(r"\d\D{0,4}\d\D{0,4}\d|@|[(\[]at[)\]]", re.I)  # Quick test, because most values are short words


@lru_cache(maxsize=None)
def kind(key):
    if ADDRESS.match(key):
        return "text"
    if key in NAMES or key.startswith("contact:"):
        return "contact"
    if OTHER_NAMES.search(key) and not key.endswith("code"):
        return "other name"
    if CODES.search(key):
        return "code"
    return "text"


def is_contact(key, value):
    what = kind(key)
    if what == "contact":
        return True
    if not MAYBE.search(value):
        return False
    if what == "other name" and ONLY_NUMBER.match(value) or CHAT_LINK.search(value) or EMAIL.search(value):
        return True
    return what != "code" and PHONE.search(LINK.sub(" ", value)) is not None  # Links often contain long numbers


def scan(source, writer=None):
    """Counts the contact tags. If there is a writer, it gets every object without these tags."""
    found = Counter()
    objects = osmium.FileProcessor(source).with_filter(osmium.filter.EmptyTagFilter())
    if writer:
        objects.handler_for_filtered(writer)  # Objects without any tag go straight into the copy
    for o in objects:
        contacts = [tag.k for tag in o.tags if is_contact(tag.k, tag.v)]
        found.update(contacts)
        if writer:
            writer.add(o.replace(tags=[tag for tag in o.tags if not is_contact(tag.k, tag.v)]) if contacts else o)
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
