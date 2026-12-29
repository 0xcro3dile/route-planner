#!/usr/bin/env python3
"""Checks which tags count as contact details. All numbers and addresses here are invented.

Run:  python3 tools/test_clean_contacts.py
"""
import unittest

from clean_contacts import is_contact

REMOVED = [
    ("phone", "+49 7131 123456"),
    ("website", "https://example.com"),
    ("contact:email", "info@example.com"),
    ("contact:facebook", "example"),
    # Other names
    ("operator:phone", "+49 7131 123456"),
    ("phone:mobile", "+49 160 1234567"),
    ("phone_1", "07131 123456"),
    ("mobile_phone", "0160 1234567"),
    ("disused:email", "info@example.com"),
    ("was:contact:fax", "+49 7131 123457"),
    ("phone:DE", "116117"),
    ("whatsapp", "https://wa.me/491601234567"),
    ("mobile_phone:repair", "+49 160 1234567"),
    ("emergency_telephone_code", "01601234567"),
    # Texts
    ("description", "Bei Störungen +49 711 1234-5678 anrufen"),
    ("description", "Tel.: (0711) 12345-678, Hubhöhe 3,6m"),
    ("description", "07262/1234, Mo-Fr 9.00-12.00"),
    ("description", "+49 (0)7191 / 1234-25"),
    ("note", "Infohotline: 0 160 - 1 234 567"),
    ("note", "Bitte an info@example.com schreiben"),
    ("note", "Email: info(at)example.com"),
    ("opening_hours", '"Auf Anfrage 09341 12 0"'),
    ("opening_hours", '"nach Vereinbarung unter 07161123456"'),
    ("operator", "Liegenschaftsamt, 07142/12-345"),
    ("contact:address", "Rathaus, Tel. 07131 123456"),
    ("addr:full", "Allee 1, Tel. 07131 123456"),
    ("addr:phone", "07131 123456"),
    ("addr:email", "info@example.com"),
    ("ref:store", "info@example.com"),
    # Next to a link or inside it
    ("url", "https://example.com;info@example.com"),
    ("url", "https://example.com;07131 123456"),
    ("url", "https://example.com/?email=info@example.com"),
]

KEPT = [
    # Addresses
    ("addr:street", "Rötelstraße"),
    ("contact:street", "Allee"),
    ("contact:housenumber", "12"),
    ("contact:postcode", "74072"),
    ("contact:city", "Heilbronn"),
    ("contact:country", "DE"),
    ("contact:address", "Rathaus, Allee 1, 74072 Heilbronn"),
    # Names that only look similar
    ("snowmobile", "no"),
    ("shop", "mobile_phone"),
    ("payment:telephone_cards", "yes"),
    ("communication:mobile_phone", "lte"),
    ("mobile_phone:repair", "yes"),
    ("parcel_mail_in", "yes"),
    ("emergency_telephone_code", "112"),
    ("telephone_code", "+49 7947"),
    ("openGeoDB:telephone_area_code", "07131"),
    ("opening_hours:phone", "Mo-Fr 08:00-18:00"),
    # Numbers that are not phone numbers
    ("ref", "0145/813-9"),
    ("ref", "0151202132"),
    ("de:regionalschluessel", "081360027027"),
    ("gtfs:trip_id:sample", "027-11-1045062026-M#E-00"),
    ("panoramax", "d6d0cc43-376a-494d-b9b2-0074151401af"),
    ("bus_routes", "Eurolines/Touring(EU0431/0438/0450=Flixbus)"),
    ("name", "ODL Messstation 081180140"),
    ("name", "07 / 25 465 x 15 m (Asphalt)"),
    ("operator", "32 U 0564179 5421546"),
    ("source", "Vorlage 031/2020, 04 Gestaltung"),
    ("source", "https://example.social/@name0711/111337771306385846"),
    ("note", "https://example.com/app/?lat=48.80918055344015&lng=9.007019185108389"),
    ("inscription", "Jäcklein Rohrbach +21.05.1525 in Neckargartach"),
    ("inscription", "Gew. 1000 to Fbr.Nr. 012828/62"),
    ("description", "Fahrradmitnahme von 01.05.-19.10.2025"),
    ("description", "GFK192 Fasern ID 022526020150325 2948m"),
    ("maxspeed:conditional", "30 @ (Mo-Fr 07:00-17:00)"),
    ("opening_hours", "Mar 01-15 07:15-18:00; Su,PH 00:00-08:00 off"),
    ("start_date", "2021-02-02 11:00 CET"),
]


class Rules(unittest.TestCase):
    def test_removed(self):
        for key, value in REMOVED:
            with self.subTest(key=key, value=value):
                self.assertTrue(is_contact(key, value))

    def test_kept(self):
        for key, value in KEPT:
            with self.subTest(key=key, value=value):
                self.assertFalse(is_contact(key, value))


if __name__ == "__main__":
    unittest.main()
