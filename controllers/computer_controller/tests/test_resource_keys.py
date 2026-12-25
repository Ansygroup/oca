import unittest

from computer_controller.core.resource_keys import (
    browser_resource_key,
    clipboard_resource_key,
    clipboard_resource_key_for_desktop,
    desktop_resource_key,
    display_resource_key,
    process_resource_key,
    recording_resource_key,
    resource_class,
    window_resource_key,
)


class ResourceKeyTests(unittest.TestCase):
    def test_every_resource_class_has_the_normative_canonical_shape(self):
        keys = {
            "desktop": desktop_resource_key("x11::1"),
            "display": display_resource_key("display:primary"),
            "process": process_resource_key("at:spi", 42, 3),
            "window": window_resource_key("uia", "window:42", 4),
            "browser": browser_resource_key("session:1", "target:2"),
            "clipboard": clipboard_resource_key("x11::1"),
            "recording": recording_resource_key("rec_synthetic"),
        }
        self.assertEqual(keys["desktop"], "desktop:x11%3A%3A1")
        self.assertEqual(
            clipboard_resource_key_for_desktop(keys["desktop"]),
            keys["clipboard"],
        )
        self.assertEqual(keys["process"], "process:at%3Aspi:42:3")
        self.assertEqual(keys["window"], "window:uia:window%3A42:4")
        for expected_class, key in keys.items():
            with self.subTest(key=key):
                self.assertEqual(resource_class(key), expected_class)
                self.assertLessEqual(len(key), 512)

    def test_unicode_is_utf8_percent_encoded_and_round_trips(self):
        key = display_resource_key("外部:画面")
        self.assertEqual(key, "display:%E5%A4%96%E9%83%A8%3A%E7%94%BB%E9%9D%A2")
        self.assertEqual(resource_class(key), "display")

    def test_empty_overlong_and_invalid_numeric_components_are_rejected(self):
        builders = (
            lambda: display_resource_key(""),
            lambda: process_resource_key("atspi", 0, 1),
            lambda: process_resource_key("atspi", 1, 0),
            lambda: window_resource_key("uia", "window", 0),
            lambda: recording_resource_key("x" * 600),
            lambda: display_resource_key(42),
            lambda: desktop_resource_key(False),
        )
        for builder in builders:
            with (
                self.subTest(builder=builder),
                self.assertRaises((TypeError, ValueError)),
            ):
                builder()

    def test_noncanonical_or_unknown_serialized_keys_are_rejected(self):
        invalid = (
            "unknown:value",
            "window:uia:raw:colon:1",
            "window:uia:window%3a1:1",
            "window:uia:window:01",
            "process:atspi:not-a-pid:1",
            "desktop:",
            "recording:bad%escape",
        )
        for key in invalid:
            with self.subTest(key=key), self.assertRaises(ValueError):
                resource_class(key)


if __name__ == "__main__":
    unittest.main()
