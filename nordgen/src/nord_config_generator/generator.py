import asyncio
import os
import queue
import shutil
import tempfile
import threading
import time
import unicodedata
from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Protocol

from .constants import GROUP_DEDICATED_ID, TYPE_GROUPS
from .models import Coordinates, GenerationStats, Server, UserPreferences
from .permissions import secure_output_root
from .server_parser import parse_servers, valid_coordinates
from .ui import ConsoleManager, ProgressHandle
from .wireguard import ConfigTemplate, WireGuardValueError, validate_key

FILE_NAME_MAX_BYTES = 15
DIRECTORY_MAX_BYTES = 64


class ServerClient(Protocol):
    async def get_geo(self) -> Coordinates: ...

    async def get_servers(self) -> list[object]: ...


class GenerationError(RuntimeError):
    pass


@dataclass(slots=True, frozen=True)
class FileJob:
    path: Path
    content: bytes


class FilePathAllocator:
    def __init__(self) -> None:
        self._next_suffix: dict[Path, int] = {}

    def allocate(
        self,
        directory: Path,
        name_root: str,
    ) -> Path:
        base = directory / f"{name_root}.conf"
        candidate = base
        suffix = self._next_suffix.get(base, 1)

        while candidate in self._next_suffix:
            candidate = directory / f"{name_root}_{suffix}.conf"
            suffix += 1

        self._next_suffix[candidate] = 1
        self._next_suffix[base] = suffix
        return candidate


class Generator:
    def __init__(
        self,
        client: ServerClient,
        ui: ConsoleManager,
        *,
        working_directory: Path | None = None,
        time_ns: Callable[[], int] = time.time_ns,
    ) -> None:
        self.client = client
        self.ui = ui
        self.stats = GenerationStats()
        self.working_directory = working_directory or Path.cwd()
        self._time_ns = time_ns

    async def process(
        self,
        private_key: str,
        preferences: UserPreferences,
    ) -> Path:
        self.stats = GenerationStats()
        preferences.validate()
        _validate_groups(preferences)

        try:
            validate_key(private_key)
        except WireGuardValueError as error:
            raise GenerationError(f"invalid private key: {error}") from error

        with self.ui.status("Fetching data..."):
            geo_task: asyncio.Task[Coordinates] = asyncio.create_task(self.client.get_geo())
            servers_task: asyncio.Task[list[object]] = asyncio.create_task(
                self.client.get_servers()
            )

            try:
                raw_servers = await servers_task
                if not raw_servers:
                    raise GenerationError("server data was empty")
            except BaseException:
                geo_task.cancel()
                await asyncio.gather(
                    geo_task,
                    return_exceptions=True,
                )
                raise

            try:
                coordinates = await geo_task
            except Exception:
                coordinates = None

        self.ui.success("Fetched server data")

        observer = coordinates
        if observer is None or not valid_coordinates(
            observer.latitude,
            observer.longitude,
        ):
            observer = None
            self.ui.info("Location unavailable; optimizing equal-load servers by name")

        temporary_root: Path | None = None
        committed = False

        try:
            with self.ui.status("Processing dataset..."):
                parsed = parse_servers(
                    raw_servers,
                    observer,
                    preferences.groups,
                    preferences.exclude_dedicated,
                    preferences.use_ip,
                )
                del raw_servers, servers_task
                await asyncio.sleep(0)
                parsed.sort(key=_server_sort_key)

                unique_servers: list[Server] = []
                seen_hostnames: set[str] = set()

                for server in parsed:
                    if server.hostname in seen_hostnames:
                        continue

                    seen_hostnames.add(server.hostname)
                    unique_servers.append(server)

                del parsed, seen_hostnames
                if not unique_servers:
                    raise GenerationError("no servers matched filters")

                output_name = _output_directory_name(self._time_ns())

                try:
                    temporary_root = Path(
                        tempfile.mkdtemp(
                            prefix=".nordgen-",
                            dir=self.working_directory,
                        )
                    )
                except OSError as error:
                    raise GenerationError(f"create temporary output directory: {error}") from error

                secure_output_root(temporary_root)

                jobs = self._build_jobs(
                    temporary_root,
                    unique_servers,
                    private_key,
                    preferences,
                )

            del unique_servers
            self.ui.success("Dataset processed")

            await self._write_jobs(
                temporary_root,
                jobs,
            )

            final_path = self.working_directory / output_name

            try:
                final_path.lstat()
            except FileNotFoundError:
                pass
            except OSError as error:
                raise GenerationError(f"inspect output destination: {error}") from error
            else:
                raise GenerationError(
                    f"commit output directory: destination already exists: {final_path}"
                )

            try:
                temporary_root.rename(final_path)
            except OSError as error:
                raise GenerationError(f"commit output directory: {error}") from error

            committed = True
            self.ui.success("Configuration files written")
            return final_path
        finally:
            if temporary_root is not None and not committed:
                shutil.rmtree(
                    temporary_root,
                    ignore_errors=True,
                )

    def _build_jobs(
        self,
        root: Path,
        servers: list[Server],
        private_key: str,
        preferences: UserPreferences,
    ) -> list[FileJob]:
        allocator = FilePathAllocator()
        jobs: list[FileJob] = []
        best_jobs: list[FileJob] = []
        directories: dict[tuple[str, str, str], Path] = {}
        template = ConfigTemplate(private_key, preferences.dns, preferences.keepalive)

        for server in servers:
            key = (server.combo, server.country, server.city)
            directory = directories.get(key)
            best_directory = None
            if directory is None:
                location = Path(
                    *(canonical_path_segment(part, DIRECTORY_MAX_BYTES) for part in key)
                )
                directory = root / "configs" / location
                directories[key] = directory
                best_directory = root / "best_configs" / location

            name_root = canonical_path_segment(
                server.name,
                FILE_NAME_MAX_BYTES,
            )
            path = allocator.allocate(
                directory,
                name_root,
            )
            endpoint = server.station if preferences.use_ip else server.hostname

            try:
                content = template.render(server.public_key, endpoint)
            except WireGuardValueError as error:
                raise GenerationError(f"server {server.hostname}: {error}") from error

            jobs.append(FileJob(path, content))

            if best_directory is not None:
                best_path = allocator.allocate(best_directory, name_root)
                best_jobs.append(FileJob(best_path, content))

        self.stats = GenerationStats(total=len(jobs), best=len(best_jobs))
        jobs.extend(best_jobs)
        return jobs

    async def _write_jobs(
        self,
        root: Path,
        jobs: list[FileJob],
    ) -> None:
        if not jobs:
            self.ui.check_output()
            return

        with self.ui.status("Preparing file system..."):
            directories: set[Path] = set()

            for parent in {job.path.parent for job in jobs}:
                try:
                    relative_directory = parent.relative_to(root)
                except ValueError as error:
                    raise GenerationError(
                        f"configuration path escapes output root: {parent}"
                    ) from error

                directory = root

                for segment in relative_directory.parts:
                    if segment == os.pardir:
                        raise GenerationError(f"configuration path escapes output root: {parent}")

                    directory /= segment
                    directories.add(directory)

            try:
                for directory in sorted(
                    directories,
                    key=lambda path: (
                        len(path.parts),
                        os.fspath(path),
                    ),
                ):
                    if os.name == "nt":
                        directory.mkdir()
                    else:
                        directory.mkdir(mode=0o700)
                        directory.chmod(0o700)
            except OSError as error:
                raise GenerationError(f"prepare output directories: {error}") from error

        self.ui.success("File system prepared")

        stop_event = threading.Event()

        with self.ui.progress(
            len(jobs),
            "Writing all configs",
        ) as progress:
            write_task = asyncio.create_task(
                asyncio.to_thread(
                    _write_jobs_parallel,
                    jobs,
                    progress,
                    stop_event,
                )
            )

            try:
                await asyncio.shield(write_task)
            except asyncio.CancelledError:
                stop_event.set()

                while True:
                    try:
                        await asyncio.shield(write_task)
                    except asyncio.CancelledError:
                        if not write_task.done():
                            continue
                    except Exception:
                        pass
                    break

                raise

        self.ui.check_output()


def canonical_path_segment(
    segment: str,
    maximum_bytes: int = 0,
) -> str:
    normalized = segment.strip().lower()
    mapped = normalized
    if not normalized.isalnum():
        mapped = "".join(
            "_"
            if (
                unicodedata.category(character).startswith("C")
                or character.isspace()
                or character in '<>:"/\\|?*'
            )
            else character
            for character in normalized
        )

    if maximum_bytes > 0:
        mapped = truncate_utf8(
            mapped,
            maximum_bytes,
        )

    mapped = mapped.rstrip(". ")

    if mapped in {"", ".", ".."}:
        return "unknown"

    if _is_windows_reserved_name(mapped):
        mapped = f"_{mapped}"

        if maximum_bytes > 0:
            mapped = truncate_utf8(
                mapped,
                maximum_bytes,
            )

        mapped = mapped.rstrip(". ")

    return mapped


def truncate_utf8(
    value: str,
    maximum_bytes: int,
) -> str:
    encoded = value.encode()

    if maximum_bytes <= 0 or len(encoded) <= maximum_bytes:
        return value

    truncated = encoded[:maximum_bytes]

    while truncated:
        try:
            return truncated.decode()
        except UnicodeDecodeError:
            truncated = truncated[:-1]

    return ""


def _is_windows_reserved_name(
    segment: str,
) -> bool:
    base = segment.split(
        ".",
        1,
    )[0].upper()

    if base in {
        "CON",
        "PRN",
        "AUX",
        "NUL",
        "CLOCK$",
        "CONIN$",
        "CONOUT$",
    }:
        return True

    return len(base) == 4 and base[:3] in {"COM", "LPT"} and base[3] in "123456789¹²³"


def _validate_groups(
    preferences: UserPreferences,
) -> None:
    seen: set[str] = set()

    for group in preferences.groups:
        if group not in TYPE_GROUPS:
            raise ValueError(f'unknown server group identifier "{group}"')

        if group in seen:
            raise ValueError(f'duplicate server group identifier "{group}"')

        seen.add(group)

        if preferences.exclude_dedicated and group == GROUP_DEDICATED_ID:
            raise ValueError("cannot require the dedicated group while excluding dedicated servers")


def _server_sort_key(
    server: Server,
) -> tuple[
    int,
    float,
    str,
    str,
    str,
    str,
    str,
    str,
]:
    return (
        server.load,
        server.distance,
        server.hostname,
        server.combo,
        server.country,
        server.city,
        server.station,
        server.public_key,
    )


def _output_directory_name(
    now_ns: int,
) -> str:
    seconds, nanoseconds = divmod(
        now_ns,
        1_000_000_000,
    )
    timestamp = datetime.fromtimestamp(seconds).strftime("%Y%m%d_%H%M%S")
    return f"nordvpn_configs_{timestamp}_{nanoseconds:09d}"


def _write_jobs_parallel(
    jobs: list[FileJob],
    progress: ProgressHandle,
    stop_event: threading.Event,
) -> None:
    job_queue: queue.SimpleQueue[FileJob] = queue.SimpleQueue()

    for job in jobs:
        job_queue.put_nowait(job)

    worker_count = min(
        len(jobs),
        max(
            2,
            min(
                32,
                (os.cpu_count() or 1) * 2,
            ),
        ),
    )
    first_error: BaseException | None = None
    error_lock = threading.Lock()

    def worker() -> None:
        nonlocal first_error

        while not stop_event.is_set():
            try:
                job = job_queue.get_nowait()
            except queue.Empty:
                return

            try:
                _write_file_exclusive(
                    job.path,
                    job.content,
                )
                progress.advance()
            except BaseException as error:
                with error_lock:
                    if first_error is None:
                        first_error = error

                stop_event.set()
                return

    workers = [threading.Thread(target=worker) for _ in range(worker_count)]

    started = 0
    try:
        for thread in workers:
            thread.start()
            started += 1
    except BaseException:
        stop_event.set()
        raise
    finally:
        for thread in workers[:started]:
            thread.join()

    if first_error is not None:
        raise GenerationError(f"write configuration files: {first_error}") from first_error

    if stop_event.is_set() or not job_queue.empty():
        raise GenerationError("configuration write stopped before completion")


def _write_file_exclusive(
    path: Path,
    content: bytes,
) -> None:
    descriptor = os.open(
        path,
        os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_BINARY", 0),
        0o600,
    )

    try:
        try:
            while content:
                written = os.write(descriptor, content)
                if not written:
                    raise OSError("configuration write made no progress")
                content = content[written:]
        finally:
            os.close(descriptor)
    except BaseException:
        try:
            path.unlink()
        except OSError:
            pass
        raise
