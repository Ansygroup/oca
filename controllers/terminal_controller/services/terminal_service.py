"""
Terminal service for handling terminal operations.
"""

import asyncio
import base64
import logging
import os
import queue
import shlex
import subprocess
import sys
import threading
import time
import uuid
from pathlib import Path
from typing import Dict, Optional, Union

from models.schemas import TerminalResponse
from service_child_env import host_child_environment

logger = logging.getLogger(__name__)

PathLike = Union[str, Path]


class AsyncOperation:
    """Represents an asynchronous terminal operation."""

    def __init__(
        self,
        operation_id: str,
        command: str,
        working_directory: str,
        timeout: Optional[float] = None,
    ):
        self.operation_id = operation_id
        self.command = command
        self.status = "pending"
        self.started_at = time.time()
        self.completed_at = None
        self.timeout = timeout
        self.result = None
        self.working_directory = working_directory


class TerminalService:
    """Service for handling terminal operations with persistent session."""

    def __init__(self):
        self.encoding = "utf-8"
        self._last_output = ""
        self._working_directory = os.getcwd()
        # set_working_directory records a directory; the shell moves there before its next command.
        self._shell_directory_stale = False
        self._operation_count = 0
        self._active_operations: Dict[str, AsyncOperation] = {}
        self._background_tasks: Dict[str, asyncio.Task] = {}
        self._process = None
        self._output_queue = queue.Queue()
        self._command_lock = asyncio.Lock()
        self._reader_thread = None
        self._initialize_session()
        logger.info(
            f"TerminalService initialized with working directory: {self._working_directory}"
        )

    def _initialize_session(self):
        """Initialize a persistent terminal session."""
        if not os.path.isdir(self._working_directory):
            # The directory was removed after it was chosen; a shell cannot start there.
            fallback = os.path.expanduser("~")
            logger.warning(
                "Working directory %s no longer exists; starting the session in %s",
                self._working_directory, fallback,
            )
            self._working_directory = fallback
        self._shell_directory_stale = False
        try:
            if sys.platform == "win32":
                # Windows: Use PowerShell with better configuration
                self._process = subprocess.Popen(
                    ["powershell", "-NoExit", "-NoProfile", "-Command", "-"],
                    stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,  # Combine stderr with stdout
                    text=True,
                    encoding="utf-8",
                    bufsize=0,
                    cwd=self._working_directory,
                    shell=False,
                    creationflags=subprocess.CREATE_NO_WINDOW
                    if hasattr(subprocess, "CREATE_NO_WINDOW")
                    else 0,
                )
                logger.info("Initialized PowerShell session for Windows")
                self._process.stdin.write(
                    "[Console]::InputEncoding = [Console]::OutputEncoding = "
                    "$OutputEncoding = New-Object System.Text.UTF8Encoding($false)\n"
                )
                self._process.stdin.flush()
            else:
                # A persistent non-interactive shell must not emit prompts or
                # source user startup files into the command output protocol.
                self._process = subprocess.Popen(
                    ["/bin/bash", "--noprofile", "--norc"],
                    stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,  # Combine stderr with stdout
                    text=True,
                    encoding="utf-8",
                    bufsize=0,
                    cwd=self._working_directory,
                    shell=False,
                    # Commands run host programs, so they get the host's library path, not the bundle's.
                    env=host_child_environment(drop=("BASH_ENV", "ENV")),
                )
                logger.info("Initialized bash session for Unix/Linux/Mac")

            # Start output reader thread for non-blocking reads
            self._start_output_reader()

        except Exception as e:
            logger.error(f"Failed to initialize terminal session: {e}")
            raise

    def _start_output_reader(self):
        """Start a background thread to read output from the process."""

        process, output_queue = self._process, self._output_queue

        def read_output():
            try:
                while process:
                    line = process.stdout.readline()
                    if line:
                        output_queue.put(line.rstrip("\n\r"))
                    else:
                        break
            except Exception as e:
                logger.error(f"Error in output reader thread: {e}")
                output_queue.put(f"ERROR: {e}")

        self._reader_thread = threading.Thread(target=read_output, daemon=True)
        self._reader_thread.start()

    def _ensure_session(self):
        """Ensure the terminal session is alive."""
        if not self._process or self._process.poll() is not None:
            logger.warning("Terminal session died, reinitializing...")
            self._close_session()
            self._output_queue = queue.Queue()
            self._initialize_session()

    async def read_file(
        self, path: PathLike, encoding: Optional[str] = None
    ) -> TerminalResponse:
        """Read file contents without shell interpolation or newline conversion."""
        try:
            self._operation_count += 1

            with self._resolve_filesystem_path(path).open(
                "r", encoding=encoding or self.encoding, newline=""
            ) as stream:
                content = stream.read()
            return TerminalResponse(
                success=True, output=content,
                working_directory=self._working_directory, return_code=0,
            )
        except Exception as e:
            return TerminalResponse(
                success=False,
                error=f"Error reading file: {str(e)}",
                working_directory=self._working_directory,
                return_code=1,
            )

    async def write_file(
        self, path: PathLike, content: str, encoding: Optional[str] = None
    ) -> TerminalResponse:
        """Write exactly the requested text and encoding, without a shell."""
        try:
            self._operation_count += 1

            # Encode before opening: invalid text/encoding must not truncate a file.
            content_bytes = content.encode(encoding or self.encoding)
            self._resolve_filesystem_path(path).write_bytes(content_bytes)
            return TerminalResponse(
                success=True, output=f"File written successfully: {path}",
                working_directory=self._working_directory, return_code=0,
            )
        except Exception as e:
            return TerminalResponse(
                success=False,
                error=f"Error writing file: {str(e)}",
                working_directory=self._working_directory,
                return_code=1,
            )

    async def is_directory(self, path: PathLike) -> TerminalResponse:
        """Check if path is a directory."""
        try:
            is_dir = self._resolve_filesystem_path(path).is_dir()
            return TerminalResponse(
                success=True,
                output=str(is_dir),
                working_directory=self._working_directory,
                return_code=0,
            )
        except Exception as e:
            return TerminalResponse(
                success=False,
                error=f"Error checking directory: {str(e)}",
                working_directory=self._working_directory,
                return_code=1,
            )

    async def exists(self, path: PathLike) -> TerminalResponse:
        """Check if path exists."""
        try:
            exists = self._resolve_filesystem_path(path).exists()
            return TerminalResponse(
                success=True,
                output=str(exists),
                working_directory=self._working_directory,
                return_code=0,
            )
        except Exception as e:
            return TerminalResponse(
                success=False,
                error=f"Error checking path: {str(e)}",
                working_directory=self._working_directory,
                return_code=1,
            )

    def _resolve_filesystem_path(self, path: PathLike) -> Path:
        candidate = Path(path).expanduser()
        if not candidate.is_absolute():
            candidate = Path(self._working_directory) / candidate
        return candidate

    async def run_command(
        self,
        cmd: str,
        timeout: Optional[float] = None,
        working_directory: Optional[str] = None,
    ) -> TerminalResponse:
        """Serialize access to the persistent shell and its output markers."""
        async with self._command_lock:
            return await self._run_command(cmd, timeout, working_directory)

    async def _run_command(self, cmd, timeout=None, working_directory=None):
        try:
            self._operation_count += 1
            self._ensure_session()

            # Change directory if specified
            target = None
            if working_directory and working_directory != self._working_directory:
                # Relative paths are relative to the session, not to this process.
                resolved = os.path.abspath(os.path.join(
                    self._working_directory, os.path.expanduser(working_directory)))
                if not os.path.isdir(resolved):
                    # Recording a missing directory would also break every later session restart.
                    return TerminalResponse(
                        success=False,
                        error=f"Working directory does not exist: {working_directory}",
                        working_directory=self._working_directory,
                        return_code=1,
                    )
                if not os.access(resolved, os.X_OK):
                    # A failed cd would leave the command running in the previous directory.
                    return TerminalResponse(
                        success=False,
                        error=f"Working directory is not accessible: {working_directory}",
                        working_directory=self._working_directory,
                        return_code=1,
                    )
                target = resolved
            elif self._shell_directory_stale:
                target = self._working_directory
            if target:
                cd_cmd = (
                    f"cd {shlex.quote(target)}"
                    if sys.platform != "win32"
                    else "Set-Location -LiteralPath '{}'".format(target.replace("'", "''"))
                )
                self._process.stdin.write(cd_cmd + "\n")
                self._process.stdin.flush()
                self._working_directory = target
                self._shell_directory_stale = False
                await asyncio.sleep(0.2)  # Give time for directory change

            logger.info(
                f"Running command: {cmd} in directory: {self._working_directory}"
            )

            # Clear the output queue
            while not self._output_queue.empty():
                try:
                    self._output_queue.get_nowait()
                except queue.Empty:
                    break

            # Add command termination marker
            marker = f"___COMMAND_DONE_{uuid.uuid4().hex}___"

            if sys.platform == "win32":
                marker_cmd = (
                    "$nocaCommandOK=$?; "
                    "$nocaCommandCode=if ($LASTEXITCODE -ne 0) { $LASTEXITCODE } "
                    "elseif ($nocaCommandOK) { 0 } else { 1 }; "
                    f"Write-Output ('{marker}' + $nocaCommandCode)"
                )
                # PowerShell's redirected command reader chooses its encoding
                # before InputEncoding can be set. Send ASCII transport only.
                encoded = base64.b64encode((cmd + "\n" + marker_cmd).encode("utf-8")).decode("ascii")
                cmd = (
                    "$global:LASTEXITCODE=0\ntry { Invoke-Expression "
                    "([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('"
                    + encoded + "'))) } catch { Write-Output $_; "
                    + f"Write-Output '{marker}1'" + " }"
                )
                marker_cmd = ""
            else:
                # The marker also reports the shell's directory, which commands may change with cd.
                marker_cmd = f"printf '%s%s %s\\n' '{marker}' $? \"$PWD\""

            # Execute command with marker
            self._process.stdin.write(f"{cmd}\n{marker_cmd}\n")
            self._process.stdin.flush()

            # Read output until marker with timeout
            output_lines = []
            start_time = time.monotonic()
            marker_found = False
            return_code = None
            effective_timeout = timeout or 30  # Default 30 second timeout

            while not marker_found:
                if (time.monotonic() - start_time) > effective_timeout:
                    # A timed-out shell can still emit output and its marker.
                    # Discard the session so these cannot enter the next result.
                    self._close_session()
                    self._output_queue = queue.Queue()
                    return TerminalResponse(
                        success=False,
                        error=f"Command timed out after {effective_timeout} seconds",
                        working_directory=self._working_directory,
                        return_code=1,
                    )

                try:
                    # Non-blocking read from queue
                    line = self._output_queue.get(timeout=0.1)
                    # Commands need not end their output with a newline. The
                    # marker may therefore share the final output line.
                    prefix, separator, status = line.partition(marker)
                    if separator:
                        status, _, shell_directory = status.partition(" ")
                        try:
                            return_code = int(status)
                        except ValueError:
                            pass
                        else:
                            if shell_directory:
                                self._working_directory = shell_directory
                            if prefix:
                                output_lines.append(prefix)
                            marker_found = True
                            break
                    output_lines.append(line)
                except queue.Empty:
                    if self._process.poll() is not None and not self._reader_thread.is_alive():
                        return_code = self._process.returncode
                        break
                    await asyncio.sleep(0.1)
                    continue
                except Exception as e:
                    logger.error(f"Error reading output: {e}")
                    break

            output_str = "\n".join(output_lines)
            self._last_output = output_str

            return TerminalResponse(
                success=return_code == 0,
                output=output_str,
                error=None if return_code == 0 else f"Command exited with status {return_code}",
                return_code=return_code,
                working_directory=self._working_directory,
            )

        except Exception as e:
            import traceback

            error_details = f"Exception: {type(e).__name__}: {str(e)}"
            logger.error(f"Command execution failed: {error_details}")
            logger.error(f"Traceback: {traceback.format_exc()}")

            return TerminalResponse(
                success=False,
                error=f"Error running command: {error_details}",
                working_directory=self._working_directory,
                return_code=1,
            )

    async def start_async_command(
        self, cmd: str, timeout: Optional[float] = None
    ) -> str:
        """Start an asynchronous command and return operation ID."""
        operation_id = str(uuid.uuid4())
        operation = AsyncOperation(operation_id, cmd, self._working_directory, timeout)
        self._active_operations[operation_id] = operation

        # Create background task
        task = asyncio.create_task(self._run_async_command(operation))
        self._background_tasks[operation_id] = task

        logger.info(f"Started async operation {operation_id}: {cmd}")
        return operation_id

    async def _run_async_command(self, operation: AsyncOperation):
        """Run command asynchronously and update operation status."""
        try:
            operation.status = "running"
            result = await self.run_command(operation.command, operation.timeout)
            operation.result = result
            operation.status = "completed" if result.success else "failed"
        except Exception as e:
            operation.result = TerminalResponse(
                success=False,
                error=str(e),
                working_directory=operation.working_directory,
                return_code=1,
            )
            operation.status = "failed"
        finally:
            operation.completed_at = time.time()
            # Remove from background tasks
            if operation.operation_id in self._background_tasks:
                del self._background_tasks[operation.operation_id]

    def get_operation_status(self, operation_id: str) -> Optional[AsyncOperation]:
        """Get status of an async operation."""
        return self._active_operations.get(operation_id)

    def get_active_operations(self) -> Dict[str, AsyncOperation]:
        """Get all active operations."""
        return self._active_operations.copy()

    def cancel_operation(self, operation_id: str) -> bool:
        """Cancel an async operation."""
        if operation_id in self._background_tasks:
            task = self._background_tasks[operation_id]
            task.cancel()

            if operation_id in self._active_operations:
                operation = self._active_operations[operation_id]
                operation.status = "cancelled"
                operation.completed_at = time.time()
                operation.result = TerminalResponse(
                    success=False,
                    error="Operation cancelled",
                    working_directory=operation.working_directory,
                    return_code=1,
                )

            return True
        return False

    def get_working_directory(self) -> str:
        """Get current working directory."""
        return self._working_directory

    def set_working_directory(self, path: str) -> bool:
        """Set working directory."""
        try:
            if os.path.isdir(path):
                self._working_directory = os.path.abspath(path)
                self._shell_directory_stale = True
                return True
            return False
        except Exception:
            return False

    def cleanup_completed_operations(self, max_age_seconds: float = 3600):
        """Clean up completed operations older than max_age_seconds."""
        current_time = time.time()
        to_remove = []

        for op_id, operation in self._active_operations.items():
            if (
                operation.completed_at
                and (current_time - operation.completed_at) > max_age_seconds
            ):
                to_remove.append(op_id)

        for op_id in to_remove:
            del self._active_operations[op_id]
            logger.info(f"Cleaned up operation {op_id}")

        return len(to_remove)

    def _close_session(self):
        """Release the shell and its pipes before replacing or destroying it."""
        process = getattr(self, "_process", None)
        if process:
            try:
                if process.poll() is None:
                    process.terminate()
                process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=2)
            reader = getattr(self, "_reader_thread", None)
            if reader:
                reader.join(timeout=2)
            for stream in (process.stdin, process.stdout):
                if stream:
                    stream.close()
            self._process = None

    def __del__(self):
        """Cleanup when service is destroyed."""
        self._close_session()
