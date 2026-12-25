class HarnessSuspendRequested(Exception):
    """Signal that execution should checkpoint and suspend."""

    def __init__(self, reason: str):
        super().__init__(reason)
        self.reason = reason
