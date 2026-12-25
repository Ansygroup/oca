import hashlib
import io
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from PIL import Image

from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterCaptureResult,
    AdapterMethod,
)
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.scalars import Lane, Rect, RoundingRule
from computer_controller.contracts.states import (
    ArtifactPayload,
    CursorMetadata,
    ImageMediaType,
    InlinePayload,
    VisualCaptureQuery,
    VisualGeometry,
)
from computer_controller.contracts.stores import (
    StateFound,
    RootLifecycle,
    StatePurpose,
    StateStoreGet,
)
from computer_controller.contracts.testing.builders import (
    build_adapter_context,
    build_root_record,
    synthetic_timestamp,
)
from computer_controller.contracts.testing.controls import (
    ManualCancellation,
    ManualClock,
)
from computer_controller.contracts.testing.fakes import RecordingVisualAdapter
from computer_controller.core.artifacts import (
    ArtifactCapacityError,
    ArtifactNotFoundError,
    BaseArtifactStore,
)
from computer_controller.core.identities import OpaqueIdAuthority
from computer_controller.core.states import (
    StateStoreLimits,
    VisualStateStore,
)
from computer_controller.services.visual_capture import (
    VisualCaptureError,
    VisualCapturePayloadError,
    VisualCaptureService,
    VisualCaptureUnsupported,
)


PRINCIPAL = "0" * 16


def image_bytes(
    width: int = 10,
    height: int = 5,
    *,
    media_type: str = "image/png",
) -> bytes:
    output = io.BytesIO()
    image = Image.new("RGB", (width, height), color=(20, 40, 60))
    image.save(output, format="PNG" if media_type == "image/png" else "JPEG")
    return output.getvalue()


def capture_result(
    *,
    payload: bytes | None = None,
    cursor: CursorMetadata | None = None,
    geometry: VisualGeometry | None = None,
    media_type: str = "image/png",
    captured_at: str = synthetic_timestamp(),
) -> AdapterCaptureResult:
    return AdapterCaptureResult(
        backend="synthetic-capture",
        image_bytes=payload or image_bytes(media_type=media_type),
        media_type=media_type,
        geometry=geometry
        or VisualGeometry(
            image_width_px=10,
            image_height_px=5,
            capture_origin_desktop_px={"x": -20, "y": 10},
            capture_bounds_desktop_px={
                "x": -20,
                "y": 10,
                "width": 10,
                "height": 5,
            },
            display_scale=1.0,
            capture_to_desktop_transform={
                "a": 1.0,
                "b": 0.0,
                "c": 0.0,
                "d": 1.0,
                "tx": -20.0,
                "ty": 10.0,
            },
            rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
        ),
        cursor=cursor
        or CursorMetadata(
            system_cursor_included=True,
            cursor_position_desktop_px={"x": -18, "y": 12},
            composition_confirmed=True,
        ),
        captured_at=captured_at,
    )


def capabilities() -> AdapterCapabilities:
    return AdapterCapabilities(
        methods=[AdapterMethod.CAPTURE_VISUAL],
        capture_backend="synthetic-capture",
        rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
        platform_details={},
    )


class ArtifactStoreTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.clock = ManualClock()
        self.identities = OpaqueIdAuthority(
            key=b"a" * 32,
            nonce_source=lambda size: b"b" * size,
        )

    def store(self, *, count_max: int = 2, bytes_max: int = 100):
        return BaseArtifactStore(
            root=Path(self.temporary.name),
            identities=self.identities,
            clock=self.clock,
            count_max=count_max,
            bytes_max=bytes_max,
        )

    def put(self, store: BaseArtifactStore, payload: bytes = b"synthetic"):
        return store.put_screenshot(
            payload,
            principal_hash=PRINCIPAL,
            media_type="image/png",
            sha256=hashlib.sha256(payload).hexdigest(),
            expires_at="2026-01-01T00:00:01.000Z",
            state_id="state_synthetic",
        )

    def test_download_hold_defers_deletion(self):
        store = self.store()
        payload = self.put(store)
        with store.download_path(
            payload.artifact_id,
            principal_hash=PRINCIPAL,
        ) as path:
            self.assertEqual(path.read_bytes(), b"synthetic")
            self.assertFalse(store.delete(payload.artifact_id))
            self.assertTrue(path.exists())
        self.assertFalse(path.exists())
        with self.assertRaises(ArtifactNotFoundError):
            store.record(payload.artifact_id, principal_hash=PRINCIPAL)

    def test_artifact_identity_is_principal_bound(self):
        store = self.store()
        payload = self.put(store)
        with self.assertRaises(ArtifactNotFoundError):
            store.record(
                payload.artifact_id,
                principal_hash="1" * 16,
            )

    def test_artifact_sync_uses_writable_temporary_descriptor(self):
        original_fdopen = os.fdopen
        writable_descriptors: set[int] = set()

        def open_writable(descriptor: int, mode: str):
            self.assertEqual(mode, "wb")
            writable_descriptors.add(descriptor)
            return original_fdopen(descriptor, mode)

        def sync_writable(descriptor: int):
            self.assertIn(descriptor, writable_descriptors)

        with (
            patch(
                "computer_controller.core.artifacts.os.fdopen",
                side_effect=open_writable,
            ),
            patch(
                "computer_controller.core.artifacts.os.fsync",
                side_effect=sync_writable,
            ),
        ):
            payload = self.put(self.store())
        self.assertTrue(writable_descriptors)
        self.assertIsNotNone(payload.artifact_id)

    def test_expiry_and_capacity_are_bounded(self):
        store = self.store(count_max=1, bytes_max=10)
        payload = self.put(store, b"12345")
        with self.assertRaises(ArtifactCapacityError):
            self.put(store, b"67890")
        self.clock.advance_ms(1_001)
        self.assertEqual(store.diagnostics().entries, 0)
        with self.assertRaises(ArtifactNotFoundError):
            store.record(payload.artifact_id, principal_hash=PRINCIPAL)

    def test_zero_staging_limits_are_rejected_instead_of_defaulted(self):
        cases = (
            ({"staging_count_max": 0}, "staging count capacity"),
            ({"staging_bytes_max": 0}, "staging byte capacity"),
        )
        for overrides, message in cases:
            with self.subTest(overrides=overrides):
                with self.assertRaisesRegex(ValueError, message):
                    BaseArtifactStore(
                        root=Path(self.temporary.name),
                        identities=self.identities,
                        clock=self.clock,
                        count_max=1,
                        bytes_max=10,
                        **overrides,
                    )

    def test_one_bounded_staging_slot_supports_state_store_pressure_eviction(self):
        store = BaseArtifactStore(
            root=Path(self.temporary.name),
            identities=self.identities,
            clock=self.clock,
            count_max=1,
            bytes_max=10,
            staging_count_max=2,
            staging_bytes_max=20,
        )
        first = self.put(store, b"123456")
        second = self.put(store, b"abcdef")
        diagnostics = store.diagnostics()
        self.assertEqual(diagnostics.entries, 2)
        self.assertEqual(diagnostics.bytes_used, 12)
        self.assertTrue(store.delete(first.artifact_id))
        self.assertEqual(store.diagnostics().bytes_used, 6)
        self.assertIsNotNone(
            store.record(second.artifact_id, principal_hash=PRINCIPAL)
        )


class VisualCaptureServiceTests(unittest.TestCase):
    def setUp(self):
        self.clock = ManualClock()
        self.identities = OpaqueIdAuthority(
            key=b"c" * 32,
            nonce_source=lambda size: b"d" * size,
        )
        root = build_root_record(lane=Lane.VISUAL)
        descriptor = root.descriptor.model_copy(
            update={
                "bounds": Rect(
                    x=-20.0,
                    y=10.0,
                    width=10.0,
                    height=5.0,
                )
            }
        )
        self.root = root.model_copy(
            update={
                "descriptor": descriptor,
                "service_instance_id": self.identities.service_instance_id,
            }
        )
        self.state_store = VisualStateStore(
            service_instance_id=self.identities.service_instance_id,
            clock=self.clock,
            limits=StateStoreLimits(
                ttl_ms=30_000,
                global_count=8,
                bytes_max=1_000_000,
            ),
        )

    def service(
        self,
        adapter: RecordingVisualAdapter,
        *,
        inline_limit: int = 1_000_000,
        artifact_store: BaseArtifactStore | None = None,
        config: RuntimeConfig | None = None,
    ) -> VisualCaptureService:
        return VisualCaptureService(
            adapter=adapter,
            state_store=self.state_store,
            artifact_store=artifact_store,
            identities=self.identities,
            clock=self.clock,
            config=config or RuntimeConfig(inline_image_bytes_max=inline_limit),
        )

    def capture(self, service: VisualCaptureService, **query):
        return service.capture(
            VisualCaptureQuery(**query),
            context=build_adapter_context(),
            principal_hash=PRINCIPAL,
            root=self.root,
            resource_epoch=7,
        )

    def test_inline_capture_is_validated_and_published(self):
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
            observe_semantic=AssertionError("semantic data must not be read"),
        )
        data = self.capture(self.service(adapter), model_width=5)
        self.assertIsInstance(data.state.image, InlinePayload)
        self.assertEqual(data.state.header.resource_epoch, 7)
        self.assertEqual(data.state.geometry.model_image_width_px, 5)
        self.assertEqual(data.state.geometry.model_image_height_px, 2)
        self.assertEqual(
            data.state.geometry.model_to_capture_transform.a,
            2.0,
        )
        stored = self.state_store.get(
            StateStoreGet(
                state_id=data.state.header.state_id,
                principal_hash=PRINCIPAL,
                purpose=StatePurpose.READ,
            )
        )
        self.assertIsInstance(stored, StateFound)
        self.assertEqual(
            [call.method for call in adapter.calls],
            ["capabilities", "capture"],
        )

    def test_linux_window_capture_accepts_visible_subset_but_not_outside_pixels(self):
        from computer_controller.contracts.adapters import AdapterPlatform
        from computer_controller.contracts.scalars import RootKind

        adapter = RecordingVisualAdapter(capabilities=capabilities(), capture=capture_result())
        service = self.service(adapter)
        descriptor = self.root.descriptor.model_copy(update={
            "kind": RootKind.WINDOW,
            "bounds": Rect(x=-25, y=5, width=20, height=15),
        })
        root = self.root.model_copy(update={"descriptor": descriptor})
        context = build_adapter_context().model_copy(update={"platform": AdapterPlatform.LINUX})
        result = service.capture(VisualCaptureQuery(), context=context,
                                 principal_hash=PRINCIPAL, root=root, resource_epoch=7)
        self.assertEqual(result.state.geometry.capture_origin_desktop_px.x, -20)
        self.assertEqual(result.state.geometry.capture_to_desktop_transform.tx, -20)
        root = root.model_copy(update={"descriptor": descriptor.model_copy(update={
            "bounds": Rect(x=100, y=100, width=20, height=15),
        })})
        with self.assertRaises(VisualCapturePayloadError):
            service.capture(VisualCaptureQuery(), context=context,
                            principal_hash=PRINCIPAL, root=root, resource_epoch=7)

    def test_cancellation_after_native_capture_prevents_state_publication(self):
        cancellation = ManualCancellation(
            "cancel_visual_successor",
            clock=self.clock,
        )

        def capture_then_cancel(request):
            del request
            cancellation.cancel()
            return capture_result()

        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_then_cancel,
        )

        with self.assertRaisesRegex(RuntimeError, "cancelled"):
            self.service(adapter).capture(
                VisualCaptureQuery(),
                context=build_adapter_context(),
                principal_hash=PRINCIPAL,
                root=self.root,
                resource_epoch=7,
                cancellation=cancellation,
            )

        self.assertEqual(self.state_store.diagnostics().entries, 0)
        self.assertEqual(
            [call.method for call in adapter.calls],
            ["capabilities", "capture"],
        )

    def test_cancellation_after_state_put_evicts_the_published_capture(self):
        cancellation = ManualCancellation(
            "cancel_visual_after_put",
            clock=self.clock,
        )
        put = self.state_store.put

        def put_then_cancel(request):
            put(request)
            cancellation.cancel()

        self.state_store.put = put_then_cancel
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
        )

        with self.assertRaisesRegex(RuntimeError, "cancelled"):
            self.service(adapter).capture(
                VisualCaptureQuery(),
                context=build_adapter_context(),
                principal_hash=PRINCIPAL,
                root=self.root,
                resource_epoch=7,
                cancellation=cancellation,
            )

        self.assertEqual(self.state_store.diagnostics().entries, 0)
        events = self.state_store.drain_events()
        self.assertEqual(len(events), 1)
        self.assertEqual(events[0].reason.value, "explicit_cleanup")

    def test_artifact_capture_is_deleted_when_cancelled_after_state_put(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        artifact_store = BaseArtifactStore(
            root=Path(temporary.name),
            identities=self.identities,
            clock=self.clock,
            count_max=2,
            bytes_max=1_000_000,
        )
        cancellation = ManualCancellation(
            "cancel_artifact_after_put",
            clock=self.clock,
        )
        put = self.state_store.put

        def put_then_cancel(request):
            put(request)
            cancellation.cancel()

        self.state_store.put = put_then_cancel
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
        )

        with self.assertRaisesRegex(RuntimeError, "cancelled"):
            self.service(
                adapter,
                inline_limit=1,
                artifact_store=artifact_store,
            ).capture(
                VisualCaptureQuery(),
                context=build_adapter_context(),
                principal_hash=PRINCIPAL,
                root=self.root,
                resource_epoch=7,
                cancellation=cancellation,
            )

        self.assertEqual(self.state_store.diagnostics().entries, 0)
        self.assertEqual(artifact_store.diagnostics().entries, 0)
        self.assertEqual(list(Path(temporary.name).iterdir()), [])

    def test_state_and_artifact_lifetime_use_the_service_clock(self):
        for captured_at in (
            "2025-01-01T00:00:00.000Z",
            "2027-01-01T00:00:00.000Z",
        ):
            with self.subTest(captured_at=captured_at):
                temporary = tempfile.TemporaryDirectory()
                self.addCleanup(temporary.cleanup)
                artifact_store = BaseArtifactStore(
                    root=Path(temporary.name),
                    identities=self.identities,
                    clock=self.clock,
                    count_max=2,
                    bytes_max=1_000_000,
                )
                self.addCleanup(artifact_store.shutdown)
                adapter = RecordingVisualAdapter(
                    capabilities=capabilities(),
                    capture=capture_result(captured_at=captured_at),
                )
                data = self.capture(
                    self.service(
                        adapter,
                        inline_limit=1,
                        artifact_store=artifact_store,
                    )
                )
                self.assertEqual(data.state.header.created_at, synthetic_timestamp())
                self.assertEqual(data.state.header.expires_at, synthetic_timestamp(30))
                self.assertIsInstance(data.state.image, ArtifactPayload)
                artifact = artifact_store.record(
                    data.state.image.artifact_id,
                    principal_hash=PRINCIPAL,
                )
                self.assertEqual(artifact.created_at, synthetic_timestamp())
                self.assertEqual(artifact.expires_at, synthetic_timestamp(30))

    def test_jpeg_capture_uses_the_requested_format(self):
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(media_type="image/jpeg"),
        )
        data = self.capture(
            self.service(adapter),
            media_type="image/jpeg",
        )
        self.assertEqual(data.state.image.media_type, ImageMediaType.JPEG)
        self.assertEqual(adapter.calls[-1].args[0].media_type, "image/jpeg")

    def test_display_capture_requires_matching_display_identity(self):
        display_geometry = capture_result().geometry.model_copy(
            update={"display_id": "display-left"}
        )
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(geometry=display_geometry),
        )
        data = self.capture(
            self.service(adapter),
            display_id="display-left",
        )
        self.assertEqual(data.state.geometry.display_id, "display-left")
        request = adapter.calls[-1].args[0]
        self.assertEqual(request.display_id, "display-left")

        mismatch = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(
                geometry=display_geometry.model_copy(
                    update={"display_id": "display-right"}
                )
            ),
        )
        with self.assertRaises(VisualCapturePayloadError):
            self.capture(
                self.service(mismatch),
                display_id="display-left",
            )
        self.assertEqual(self.state_store.diagnostics().entries, 1)

    def test_capture_admission_rejects_invalid_ownership_and_identity(self):
        other_identities = OpaqueIdAuthority(
            key=b"e" * 32,
            nonce_source=lambda size: b"f" * size,
        )
        cases = (
            (
                "negative epoch",
                self.root,
                build_adapter_context(),
                PRINCIPAL,
                -1,
                VisualCaptureQuery(),
                VisualCaptureError,
            ),
            (
                "wrong principal",
                self.root.model_copy(update={"principal_hash": "1" * 16}),
                build_adapter_context(),
                PRINCIPAL,
                7,
                VisualCaptureQuery(),
                VisualCaptureError,
            ),
            (
                "wrong service",
                self.root.model_copy(
                    update={
                        "service_instance_id": other_identities.service_instance_id
                    }
                ),
                build_adapter_context(),
                PRINCIPAL,
                7,
                VisualCaptureQuery(),
                VisualCaptureError,
            ),
            (
                "retired root",
                self.root.model_copy(update={"lifecycle": RootLifecycle.RETIRED}),
                build_adapter_context(),
                PRINCIPAL,
                7,
                VisualCaptureQuery(),
                VisualCaptureError,
            ),
            (
                "missing root capability",
                self.root.model_copy(
                    update={
                        "descriptor": self.root.descriptor.model_copy(
                            update={"capabilities": []}
                        )
                    }
                ),
                build_adapter_context(),
                PRINCIPAL,
                7,
                VisualCaptureQuery(),
                VisualCaptureUnsupported,
            ),
            (
                "wrong provider",
                self.root,
                build_adapter_context().model_copy(
                    update={"provider": "other-provider"}
                ),
                PRINCIPAL,
                7,
                VisualCaptureQuery(),
                VisualCaptureError,
            ),
            (
                "wrong query root",
                self.root,
                build_adapter_context(),
                PRINCIPAL,
                7,
                VisualCaptureQuery(root_id="root_synthetic_2"),
                VisualCaptureError,
            ),
        )
        for name, root, context, principal, epoch, query, error_type in cases:
            with self.subTest(name=name):
                adapter = RecordingVisualAdapter(
                    capabilities=capabilities(),
                    capture=capture_result(),
                )
                with self.assertRaises(error_type):
                    self.service(adapter).capture(
                        query,
                        context=context,
                        principal_hash=principal,
                        root=root,
                        resource_epoch=epoch,
                    )
                self.assertEqual(adapter.calls, [])

    def test_large_capture_uses_principal_bound_artifact(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        artifact_store = BaseArtifactStore(
            root=Path(temporary.name),
            identities=self.identities,
            clock=self.clock,
            count_max=8,
            bytes_max=1_000_000,
        )
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
        )
        data = self.capture(
            self.service(
                adapter,
                inline_limit=1,
                artifact_store=artifact_store,
            )
        )
        self.assertIsInstance(data.state.image, ArtifactPayload)
        with artifact_store.download_path(
            data.state.image.artifact_id,
            principal_hash=PRINCIPAL,
        ) as path:
            self.assertEqual(path.read_bytes(), capture_result().image_bytes)
        stored = self.state_store.get(
            StateStoreGet(
                state_id=data.state.header.state_id,
                principal_hash=PRINCIPAL,
                purpose=StatePurpose.READ,
            )
        )
        self.assertIsInstance(stored, StateFound)
        self.assertGreater(
            stored.record.estimated_bytes,
            data.state.image.decoded_bytes,
        )

    def test_state_pressure_eviction_deletes_captured_artifact_and_file(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        artifact_store = BaseArtifactStore(
            root=Path(temporary.name),
            identities=self.identities,
            clock=self.clock,
            count_max=1,
            bytes_max=1_000_000,
            staging_count_max=2,
            staging_bytes_max=2_000_000,
        )
        self.addCleanup(artifact_store.shutdown)
        state_store = VisualStateStore(
            service_instance_id=self.identities.service_instance_id,
            clock=self.clock,
            limits=StateStoreLimits(
                ttl_ms=30_000,
                global_count=1,
                bytes_max=1_000_000,
            ),
            on_eviction=artifact_store.delete_state_artifacts,
        )
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
        )
        service = VisualCaptureService(
            adapter=adapter,
            state_store=state_store,
            artifact_store=artifact_store,
            identities=self.identities,
            clock=self.clock,
            config=RuntimeConfig(inline_image_bytes_max=1),
        )

        first = self.capture(service)
        self.assertIsInstance(first.state.image, ArtifactPayload)
        first_id = first.state.image.artifact_id
        first_path = Path(
            artifact_store.record(
                first_id,
                principal_hash=PRINCIPAL,
            ).storage_path
        )
        self.assertTrue(first_path.exists())

        second = self.capture(service)
        self.assertIsInstance(second.state.image, ArtifactPayload)
        with self.assertRaises(ArtifactNotFoundError):
            artifact_store.record(first_id, principal_hash=PRINCIPAL)
        self.assertFalse(first_path.exists())
        self.assertEqual(artifact_store.diagnostics().entries, 1)

    def test_missing_backend_or_cursor_composition_fails_closed(self):
        unsupported = RecordingVisualAdapter(
            capabilities=AdapterCapabilities(
                methods=[],
                rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
                platform_details={},
            )
        )
        with self.assertRaises(VisualCaptureUnsupported):
            self.capture(self.service(unsupported))

        cursor = CursorMetadata(
            system_cursor_included=False,
            composition_confirmed=False,
        )
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(cursor=cursor),
        )
        with self.assertRaises(VisualCapturePayloadError):
            self.capture(self.service(adapter))

    def test_invalid_encoded_dimensions_fail_before_state_creation(self):
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(
                geometry=capture_result().geometry.model_copy(
                    update={"image_width_px": 11}
                )
            ),
        )
        with self.assertRaises(VisualCapturePayloadError):
            self.capture(self.service(adapter))
        self.assertEqual(self.state_store.diagnostics().entries, 0)

    def test_decompression_bomb_is_mapped_to_typed_capture_error(self):
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
        )
        with patch(
            "computer_controller.services.visual_capture.Image.open",
            side_effect=Image.DecompressionBombError("synthetic bomb"),
        ):
            with self.assertRaises(VisualCapturePayloadError):
                self.capture(self.service(adapter))
        self.assertEqual(self.state_store.diagnostics().entries, 0)

    def test_decoded_pixel_limit_fails_before_state_creation(self):
        adapter = RecordingVisualAdapter(
            capabilities=capabilities(),
            capture=capture_result(),
        )
        with self.assertRaisesRegex(
            VisualCapturePayloadError,
            "decoded-pixel limit",
        ):
            self.capture(
                self.service(
                    adapter,
                    config=RuntimeConfig(visual_capture_pixels_max=49),
                )
            )
        self.assertEqual(self.state_store.diagnostics().entries, 0)

    def test_model_presentation_dimensions_are_runtime_bounded(self):
        from computer_controller.services.visual_capture import VisualCaptureRequestError

        adapter = RecordingVisualAdapter()
        # A client error: reported as invalid input, not as a capture failure.
        with self.assertRaises(VisualCaptureRequestError) as caught:
            self.capture(
                self.service(adapter),
                model_width=8_193,
            )
        self.assertEqual(caught.exception.field, "query.model_width")
        self.assertEqual(adapter.calls, [])


if __name__ == "__main__":
    unittest.main()
