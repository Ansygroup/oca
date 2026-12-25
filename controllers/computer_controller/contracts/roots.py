"""Root discovery and lifecycle data contracts."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal

from pydantic import Field, model_validator

from .base import UNSET, Omittable, StrictModel, UnsetType
from .outcomes import DispatchStatus, ResourceEpochTransition
from .scalars import (
    ApplicationId,
    BrowserSessionId,
    BrowserTargetId,
    PrincipalHash,
    Rect,
    RootId,
    RootKind,
    ServiceId,
    Timestamp,
)


class RootCapability(str, Enum):
    SEMANTIC_OBSERVE = "semantic_observe"
    SEMANTIC_ACTION = "semantic_action"
    VISUAL_OBSERVE = "visual_observe"
    VISUAL_ACTION = "visual_action"
    ACTIVATE = "activate"
    MINIMIZE = "minimize"
    RESTORE = "restore"
    CLOSE = "close"
    MOVE = "move"
    RESIZE = "resize"


class NativeRootDescriptor(StrictModel):
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    provider_identity: Annotated[str, Field(min_length=1, max_length=512)]
    native_surface_identity: Annotated[str, Field(min_length=1, max_length=512)]
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)
    process_generation: Omittable[Annotated[int, Field(ge=1)]] = Field(
        default_factory=lambda: UNSET
    )
    kind: RootKind
    title: Omittable[Annotated[str, Field(max_length=4_096)]] = Field(default_factory=lambda: UNSET)
    app_name: Omittable[Annotated[str, Field(max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    bundle_id: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    active: bool
    focused: bool
    transient: bool
    parent_provider_identity: Omittable[Annotated[str, Field(min_length=1, max_length=512)]] = Field(default_factory=lambda: UNSET)
    capabilities: Annotated[list[RootCapability], Field(max_length=32)]

    @model_validator(mode="after")
    def process_identity_is_complete(self):
        if isinstance(self.pid, UnsetType) != isinstance(
            self.process_generation, UnsetType
        ):
            raise ValueError("pid and process_generation must be supplied together")
        return self


class RootDiscoveryBatch(StrictModel):
    """One provider enumeration before public root identities are assigned."""

    contract_version: Literal[1]
    principal_hash: PrincipalHash
    service_instance_id: ServiceId
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    provider_generation: Annotated[int, Field(ge=1)]
    authoritative: bool
    discovered_at: Timestamp
    descriptors: Annotated[list[NativeRootDescriptor], Field(max_length=10_000)]

    @model_validator(mode="after")
    def descriptors_match_provider(self):
        if any(item.provider != self.provider for item in self.descriptors):
            raise ValueError("all root descriptors must match the batch provider")
        return self


class RootObservationUpdate(StrictModel):
    root_id: RootId
    principal_hash: PrincipalHash
    observed_at: Timestamp


class RootDescriptor(StrictModel):
    root_id: RootId
    root_generation: Annotated[int, Field(ge=1)]
    kind: RootKind
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    title: Omittable[Annotated[str, Field(max_length=4_096)]] = Field(default_factory=lambda: UNSET)
    app_name: Omittable[Annotated[str, Field(max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    application_id: Omittable[ApplicationId] = Field(default_factory=lambda: UNSET)
    bundle_id: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)
    bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    active: bool
    focused: bool
    transient: bool
    parent_root_id: Omittable[RootId] = Field(default_factory=lambda: UNSET)
    capabilities: Annotated[
        list[RootCapability],
        Field(max_length=32, json_schema_extra={"set_like": True}),
    ]
    discovered_at: Timestamp
    last_seen_at: Timestamp
    rank_reason: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    browser_session_id: Omittable[BrowserSessionId] = Field(default_factory=lambda: UNSET)
    target_id: Omittable[BrowserTargetId] = Field(default_factory=lambda: UNSET)
    browser_target_generation: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def validate_browser_fields(self):
        fields = (
            self.browser_session_id,
            self.target_id,
            self.browser_target_generation,
        )
        if self.kind == RootKind.BROWSER_PAGE:
            if any(isinstance(value, UnsetType) for value in fields):
                raise ValueError("browser roots require all browser binding fields")
        elif any(not isinstance(value, UnsetType) for value in fields):
            raise ValueError("browser binding fields require browser_page kind")
        return self


class RootQuery(StrictModel):
    query: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    app: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    bundle_id: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)
    kind: Omittable[RootKind] = Field(default_factory=lambda: UNSET)
    include_transient: bool = False
    browser_session_id: Omittable[BrowserSessionId] = Field(default_factory=lambda: UNSET)
    browser_target_id: Omittable[BrowserTargetId] = Field(default_factory=lambda: UNSET)
    limit: Annotated[int, Field(ge=1, le=500)] = 100

    @model_validator(mode="after")
    def validate_browser_pair(self):
        supplied = (
            not isinstance(self.browser_session_id, UnsetType),
            not isinstance(self.browser_target_id, UnsetType),
        )
        if supplied[0] != supplied[1]:
            raise ValueError("browser session and target IDs must be supplied together")
        return self


class RootListData(StrictModel):
    roots: Annotated[list[RootDescriptor], Field(max_length=500)]
    truncated: bool


class ApplicationLifecycleCapability(str, Enum):
    ACTIVATE = "activate"
    TERMINATE = "terminate"
    FORCE_TERMINATE = "force_terminate"


class ApplicationDescriptor(StrictModel):
    application_id: ApplicationId
    pid: Annotated[int, Field(ge=1)]
    display_name: Annotated[str, Field(min_length=1, max_length=1_024)]
    bundle_id: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    executable_name: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    active: bool
    lifecycle_capabilities: Annotated[
        list[ApplicationLifecycleCapability],
        Field(max_length=3, json_schema_extra={"set_like": True}),
    ]
    root_ids: Annotated[list[RootId], Field(max_length=500)]


class ApplicationListData(StrictModel):
    applications: Annotated[list[ApplicationDescriptor], Field(max_length=10_000)]


class ApplicationLaunchRequest(StrictModel):
    bundle_id: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    executable: Omittable[Annotated[str, Field(min_length=1, max_length=4_096)]] = Field(default_factory=lambda: UNSET)
    arguments: Annotated[list[Annotated[str, Field(max_length=4_096)]], Field(max_length=256)] = []
    activate: bool = False
    deadline_ms: Annotated[int, Field(ge=100, le=120_000)] = 10_000

    @model_validator(mode="after")
    def exactly_one_executable(self):
        if isinstance(self.bundle_id, UnsetType) == isinstance(self.executable, UnsetType):
            raise ValueError("launch requires exactly one of bundle_id or executable")
        return self


class ApplicationLaunchData(StrictModel):
    application_id: Omittable[ApplicationId] = Field(default_factory=lambda: UNSET)
    process_created: bool
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)
    root_ids: Annotated[list[RootId], Field(max_length=500)]
    activation_requested: bool
    activation_dispatched: bool
    activation_observed: bool
    dispatch_status: DispatchStatus
    resource_epochs: Annotated[list[ResourceEpochTransition], Field(min_length=1, max_length=32)]


class ApplicationTerminateRequest(StrictModel):
    force: bool = False
    deadline_ms: Annotated[int, Field(ge=100, le=120_000)] = 10_000


class ApplicationTerminateData(StrictModel):
    application_id: ApplicationId
    termination_dispatched: bool
    process_exit_observed: bool
    exit_code: Omittable[Annotated[int, Field(ge=-2_147_483_648, le=2_147_483_647)]] = Field(default_factory=lambda: UNSET)
    dispatch_status: DispatchStatus
    resource_epochs: Annotated[list[ResourceEpochTransition], Field(min_length=1, max_length=32)]


class WindowOperation(str, Enum):
    ACTIVATE = "activate"
    MINIMIZE = "minimize"
    RESTORE = "restore"
    CLOSE = "close"
    MOVE = "move"
    RESIZE = "resize"


class WindowStateRequest(StrictModel):
    operation: WindowOperation
    x: Omittable[float] = Field(default_factory=lambda: UNSET)
    y: Omittable[float] = Field(default_factory=lambda: UNSET)
    width: Omittable[Annotated[float, Field(gt=0, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    height: Omittable[Annotated[float, Field(gt=0, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    may_change_focus: bool = False
    deadline_ms: Annotated[int, Field(ge=100, le=120_000)] = 10_000

    @model_validator(mode="after")
    def validate_operation_fields(self):
        geometry = {
            "x": not isinstance(self.x, UnsetType),
            "y": not isinstance(self.y, UnsetType),
            "width": not isinstance(self.width, UnsetType),
            "height": not isinstance(self.height, UnsetType),
        }
        if self.operation == WindowOperation.MOVE:
            if geometry != {
                "x": True,
                "y": True,
                "width": False,
                "height": False,
            }:
                raise ValueError("move requires only x and y")
        elif self.operation == WindowOperation.RESIZE:
            if geometry != {
                "x": False,
                "y": False,
                "width": True,
                "height": True,
            }:
                raise ValueError("resize requires only width and height")
        elif any(geometry.values()):
            raise ValueError("operation rejects geometry")
        if self.operation == WindowOperation.ACTIVATE and not self.may_change_focus:
            raise ValueError("activate requires may_change_focus=true")
        return self


class WindowStateData(StrictModel):
    root_id: RootId
    operation: WindowOperation
    dispatch_status: DispatchStatus
    observed: bool
    current_bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    active: Omittable[bool] = Field(default_factory=lambda: UNSET)
    minimized: Omittable[bool] = Field(default_factory=lambda: UNSET)
    closed: Omittable[bool] = Field(default_factory=lambda: UNSET)
    resource_epochs: Annotated[list[ResourceEpochTransition], Field(min_length=1, max_length=32)]
