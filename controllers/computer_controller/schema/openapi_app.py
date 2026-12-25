"""Canonical OpenAPI source for the production Computer Interaction surface.

P1-11 makes the production route inventory authoritative. Importing this
module does not run the application lifespan or initialize native providers.
"""

from computer_controller.main import app


__all__ = ["app"]
