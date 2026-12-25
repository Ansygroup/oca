import unittest

from computer_controller.platforms.native_window_identity import (
    NativeWindowIdentityMap,
)


class NativeWindowIdentityMapTests(unittest.TestCase):
    def _identities(self, *, maximum=10):
        tokens = iter(("one", "two", "three"))
        return NativeWindowIdentityMap(
            prefix="window-token",
            maximum=maximum,
            token_source=lambda: next(tokens),
        )

    def test_same_native_window_keeps_its_identity_after_reordering(self):
        identities = self._identities()
        window = object()

        first = identities.identity((100, 1), window)
        identities.identity((100, 1), object())
        reordered = identities.identity((100, 1), window)

        self.assertEqual(first, "window-token:one")
        self.assertEqual(reordered, first)

    def test_replacement_at_the_same_index_gets_a_new_identity(self):
        identities = self._identities()

        first = identities.identity((100, 1), object())
        replacement = identities.identity((100, 1), object())

        self.assertNotEqual(first, replacement)

    def test_old_identity_never_resolves_to_the_replacement_window(self):
        identities = self._identities()
        first_window = object()
        replacement = object()
        first = identities.identity((100, 1), first_window)

        self.assertIsNone(identities.resolve(first, (100, 1), [replacement]))
        self.assertIs(
            identities.resolve(first, (100, 1), [first_window]),
            first_window,
        )

    def test_evicted_identity_fails_closed(self):
        identities = self._identities(maximum=1)
        first_window = object()
        first = identities.identity((100, 1), first_window)
        identities.identity((100, 1), object())

        self.assertIsNone(identities.resolve(first, (100, 1), [first_window]))


if __name__ == "__main__":
    unittest.main()
