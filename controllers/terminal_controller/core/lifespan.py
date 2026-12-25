"""
Lifespan management for the Terminal Use API.
"""

import asyncio
import logging
from contextlib import asynccontextmanager

from core.config import config
from services.terminal_service import TerminalService

logger = logging.getLogger(__name__)

# Global terminal service instance
terminal_service: TerminalService = None

# Cleanup task
cleanup_task: asyncio.Task = None


async def cleanup_operations():
    """Periodically clean up completed operations."""
    while True:
        try:
            # Wait for cleanup interval
            cleanup_interval = (
                config.terminal_config.operation_cleanup_interval
                if config.terminal_config
                else 3600
            )
            await asyncio.sleep(cleanup_interval)

            # Clean up old operations
            if terminal_service:
                removed = terminal_service.cleanup_completed_operations(
                    cleanup_interval
                )
                if removed > 0:
                    logger.info(f"Cleaned up {removed} completed operations")
        except asyncio.CancelledError:
            break
        except Exception as e:
            logger.error(f"Error during cleanup: {e}")


@asynccontextmanager
async def lifespan(app):
    """Manage application lifespan."""
    global terminal_service, cleanup_task

    logger.info("Starting Terminal Use API server...")

    # Startup
    try:
        logger.info("Initializing terminal service...")
        terminal_service = TerminalService()

        # Set configuration
        if config.terminal_config:
            if config.terminal_config.working_directory:
                terminal_service.set_working_directory(
                    config.terminal_config.working_directory
                )
            if config.terminal_config.encoding:
                terminal_service.encoding = config.terminal_config.encoding

        # Start cleanup task
        cleanup_task = asyncio.create_task(cleanup_operations())
        logger.info("Started operation cleanup task")

        yield
    except Exception as e:
        logger.error(f"Error during startup: {e}")
        raise
    finally:
        # Shutdown
        logger.info("Shutting down Terminal Use API server...")
        try:
            # Cancel cleanup task
            if cleanup_task:
                cleanup_task.cancel()
                try:
                    await cleanup_task
                except asyncio.CancelledError:
                    pass

            # Cancel all active operations
            if terminal_service:
                active_ops = terminal_service.get_active_operations()
                for op_id in active_ops:
                    terminal_service.cancel_operation(op_id)
                logger.info(f"Cancelled {len(active_ops)} active operations")

            logger.info("Shutdown complete")
        except Exception as e:
            logger.error(f"Error during shutdown: {e}")


def get_terminal_service() -> TerminalService:
    """Get the global terminal service instance."""
    return terminal_service
