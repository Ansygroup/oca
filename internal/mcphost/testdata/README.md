# Python relay compatibility vectors

`python-v2.json` records values produced by the reference `noca_agent`
relay protocol v2 and authorization store. It covers canonical JSON, Ed25519
signatures, Fernet records and registration fingerprints. Tests read the fixture
directly. They do not require Python or a host agent installation.

The seed and encryption key are public test values: bytes 0 through 31.
They must never be used outside tests. The encrypted record contains only the
test signing seed. The vectors include Unicode, large integers, float exponent
boundaries and negative zero because their JSON representation affects signatures.
