"""Short independent aioquic HTTP/3/QPACK negative and positive wire vectors.

Requires isolated loopback Edge, H3_WIRE_PORT and pinned aioquic==1.9.3/pylsqpack==1.1.3.
Run from http3_rfc_conformance.py --wire-vectors or standalone against local Edge.
This is a finite protocol state/error matrix, NOT a soak/load test.
"""
import asyncio
import json
import os
import ssl
from dataclasses import dataclass
from collections import defaultdict

from aioquic.asyncio.client import connect
from aioquic.asyncio.protocol import QuicConnectionProtocol
from aioquic.quic.configuration import QuicConfiguration
from aioquic.quic.events import ConnectionTerminated, StreamDataReceived, StreamReset, StopSendingReceived
from aioquic.buffer import Buffer, encode_uint_var
import pylsqpack

HOST="127.0.0.1"
PORT=int(os.environ["H3_WIRE_PORT"])
TIMEOUT=2.0

def frame(ty,payload=b""):
    return encode_uint_var(ty)+encode_uint_var(len(payload))+payload

@dataclass(frozen=True)
class Case:
    name:str
    kind:str
    expected:int=0

class WireClient(QuicConnectionProtocol):
    def __init__(self,*args,**kwargs):
        super().__init__(*args,**kwargs)
        self.closed=asyncio.Event()
        self.error=None
        self.resets=[]
        self.stops=[]
        self.responses=defaultdict(bytes)
        self.finished=set()
    def quic_event_received(self,event):
        if isinstance(event,ConnectionTerminated):
            self.error=(event.error_code,event.reason_phrase)
            self.closed.set()
        elif isinstance(event,StreamReset):
            self.resets.append((event.stream_id,event.error_code))
        elif isinstance(event,StopSendingReceived):
            self.stops.append((event.stream_id,event.error_code))
        elif isinstance(event,StreamDataReceived):
            self.responses[event.stream_id]+=event.data
            if event.end_stream:self.finished.add(event.stream_id)

    def send_control(self,payload=b"",initial=True):
        stream=self._quic.get_next_available_stream_id(is_unidirectional=True)
        self._quic.send_stream_data(stream,b"\x00"+(frame(4) if initial else b"")+payload,end_stream=False)
        return stream

    def request(self,method=b"GET",extra=(),body=None,headers=None):
        stream=self._quic.get_next_available_stream_id(is_unidirectional=False)
        fields=headers if headers is not None else [
            (b":method",method),(b":scheme",b"https"),
            (b":authority",b"localhost"),(b":path",b"/wire-test")]
        fields=list(fields)+list(extra)
        _encoder, payload=pylsqpack.Encoder().encode(stream,fields)
        if body is None: wire=frame(1,payload)
        else:wire=frame(1,payload)+frame(0,body)
        self._quic.send_stream_data(stream,wire,end_stream=True)
        return stream

    async def await_done(self,stream,seconds=TIMEOUT):
        loop=asyncio.get_running_loop()
        deadline=loop.time()+seconds
        while loop.time()<deadline:
            if self.error is not None or any(s==stream for s,_ in self.resets) or stream in self.finished:
                return
            await asyncio.sleep(.018)

    def status(self,stream):
        data=self.responses[stream]
        if stream not in self.finished:return None
        buf=Buffer(data=data)
        status=None
        try:
            while not buf.eof():
                typ=buf.pull_uint_var()
                length=buf.pull_uint_var()
                payload=buf.pull_bytes(length)
                if typ==1:
                    _ins,fields=pylsqpack.Decoder(0,0).feed_header(stream,payload)
                    status=next((v for k,v in fields if k==b":status"),None)
        except Exception as exc:
            raise AssertionError(f"unable to decode positive H3 response: {exc} {data[:48].hex()}") from exc
        return status

CASES=[
    Case("ordinary_get","status",200),
    Case("unknown_frame_after_settings","status",200),
    Case("unknown_unidirectional_stream","status",200),
    Case("qpack_encoder_zero_capacity","status",200),
    Case("qpack_decoder_stream_cancel","status",200),
    Case("max_push_id_increase","stay",0),
    Case("valid_client_goaway","graceful",0x100),
    Case("duplicate_pseudo_method","stream",0x10e),
    Case("pseudo_after_regular_field","stream",0x10e),
    Case("connection_specific_header","stream",0x10e),
    Case("invalid_te","stream",0x10e),
    Case("content_length_mismatch","stream",0x10e),
    Case("content_length_zero_without_fin","stream",0x10e),
    Case("cancel_push_on_request_stream","connection",0x105),
    Case("client_created_push_stream_no_fin","connection",0x103),
    Case("unpromised_cancel_push","connection",0x108),
    Case("decreasing_max_push_id","connection",0x108),
    Case("max_push_id_trailing_octet","connection",0x106),
    Case("settings_truncated_field","connection",0x106),
    Case("duplicate_settings_frame","connection",0x105),
    Case("duplicate_unknown_settings_id","connection",0x109),
    Case("unknown_before_settings","connection",0x10a),
    Case("control_h2_priority_frame","connection",0x105),
    Case("control_stream_finish","connection",0x104),
    Case("control_stream_reset_after_settings","connection",0x104),
    Case("qpack_encoder_table_capacity_exceeded","connection",0x201),
    Case("qpack_encoder_critical_fin","connection",0x104),
    Case("qpack_decoder_critical_fin","connection",0x104),
    Case("qpack_encoder_incomplete_fin","connection",0x104),
    Case("qpack_decoder_zero_increment","connection",0x202),
    Case("qpack_field_required_insert_count_nonzero","connection",0x200),
    Case("qpack_field_negative_base","connection",0x200),
    Case("increasing_client_goaway","connection",0x108),
    # RFC 9114 §4.1/§4.1.2: valid extension frames and malformed fields.
    Case("unknown_frame_in_request","status",200),
    Case("unknown_unidirectional_stream_fin","status",200),
    Case("te_trailers_allowed","status",200),
    Case("empty_trailer_section","status",200),
    Case("missing_scheme","stream",0x10e),
    Case("missing_path","stream",0x10e),
    Case("duplicate_path","stream",0x10e),
    Case("uppercase_header","stream",0x10e),
    Case("response_pseudo_in_request","stream",0x10e),
    Case("unknown_request_pseudo","stream",0x10e),
    Case("transfer_encoding_field","stream",0x10e),
    Case("invalid_content_length","stream",0x10e),
    Case("trailer_pseudo_header","stream",0x10e),
    Case("trailer_pseudo_streaming","stream",0x10e),
    # RFC 9114 §4.1, §6.2 and §7.2: frame ordering and stream ownership.
    Case("data_before_headers","connection",0x105),
    Case("data_after_trailers","connection",0x105),
    Case("headers_after_trailers","connection",0x105),
    Case("settings_on_request_stream","connection",0x105),
    Case("headers_on_control_stream","connection",0x105),
    Case("control_h2_ping_frame","connection",0x105),
    Case("duplicate_qpack_encoder_stream","connection",0x103),
    Case("duplicate_qpack_decoder_stream","connection",0x103),
    Case("qpack_encoder_reset_after_settings","connection",0x104),
    Case("qpack_decoder_reset_after_settings","connection",0x104),
    # RFC 9114: additional request field and body framing boundaries.
    Case("empty_method","stream",0x10e),
    Case("empty_scheme","stream",0x10e),
    Case("empty_path","stream",0x10e),
    Case("empty_authority","stream",0x10e),
    Case("duplicate_scheme","stream",0x10e),
    Case("authority_host_mismatch","stream",0x10e),
    Case("authority_userinfo","stream",0x10e),
    Case("protocol_on_non_connect","stream",0x10e),
    Case("invalid_field_value_newline","stream",0x10e),
    Case("trailer_connection_field","stream",0x10e),
    Case("unknown_between_data_and_trailers","status",200),
    Case("unknown_after_trailers","status",200),
    Case("two_data_frames","status",200),
    # RFC 9114 §7.2.4: obsolete H2 SETTINGS are forbidden, GREASE is allowed.
    Case("settings_h2_enable_push","connection",0x109),
    Case("settings_h2_initial_window","connection",0x109),
    Case("settings_h2_max_frame","connection",0x109),
    Case("settings_unknown_grease","status",200),
    Case("authorityless_scheme_empty_path","status",501),
    # RFC 9204 §4: zero-capacity QPACK forbids insertions and acknowledgments.
    Case("qpack_decoder_section_ack_without_reference","connection",0x202),
    Case("qpack_decoder_positive_increment_zero_capacity","connection",0x202),
    Case("qpack_encoder_insert_at_zero_capacity","connection",0x201),
    Case("qpack_encoder_duplicate_at_zero_capacity","connection",0x201),
    # RFC 9114 §6.2: an unidirectional stream may end before its type header.
    Case("uni_fin_before_type","status",200),
    Case("uni_reset_before_type","status",200),
    Case("uni_fin_mid_type_varint","status",200),
    Case("uni_reset_mid_type_varint","status",200),
    Case("unknown_uni_reset_after_type","status",200),
    # RFC 9114 §7.1: FIN before the announced frame payload is complete.
    Case("truncated_data_frame_fin","connection",0x106),
    Case("truncated_headers_frame_fin","connection",0x106),
    # RFC 9220 §3 / RFC 9297 §2.1.1: boolean SETTINGS accept only 0 or 1.
    Case("settings_extended_connect_invalid_two","connection",0x109),
    Case("settings_h3_datagram_invalid_two","connection",0x109),
    Case("settings_extended_connect_zero","status",200),
    Case("settings_extended_connect_one","status",200),
    Case("settings_h3_datagram_zero","status",200),
    Case("settings_h3_datagram_one","status",200),
    # RFC 9114 §§6.2.2, 7.2.5–7.2.7: reject a forbidden push stream
    # immediately after reading type, without waiting for a push ID.
    Case("client_push_type_only","connection",0x103),
    Case("client_push_partial_id","connection",0x103),
    Case("client_push_promise_on_request","connection",0x105),
    Case("client_goaway_on_request","connection",0x105),
    Case("client_max_push_id_on_request","connection",0x105),
    Case("client_push_promise_on_control","connection",0x105),
    # RFC 9204: QPACK instructions can cross QUIC STREAM-frame boundaries.
    Case("qpack_encoder_multiple_zero_updates","status",200),
    Case("qpack_decoder_fragmented_stream_cancel","status",200),
    Case("qpack_encoder_fragmented_illegal_capacity","connection",0x201),
    # RFC 9000 §2, §4: cancel an in-flight upload, reuse the same connection.
    Case("cancel_partial_upload_then_get","status",200),
    # RFC 9114 §§4.3.1, 6.2.1, 7.2.4: positive Host fallback and
    # independent peer control-stream / SETTINGS error boundaries.
    Case("host_without_authority","status",200),
    Case("host_matches_authority","status",200),
    Case("duplicate_control_stream","connection",0x103),
    Case("settings_duplicate_known_id","connection",0x109),
    Case("settings_h2_reserved_zero","connection",0x109),
    Case("settings_h2_reserved_three","connection",0x109),
    # RFC 9114 §6.2: an unnegotiated extension type MUST be discarded or
    # aborted as soon as its type is known; it need not have an extension ID.
    Case("unnegotiated_webtransport_no_id","status_stop",200),
    Case("unnegotiated_webtransport_partial_id","status_stop",200),
    Case("unnegotiated_webtransport_complete_id","status_stop",200),
    Case("unnegotiated_grease_no_payload","status_stop",200),
    Case("unnegotiated_webtransport_burst","status_stops",200),
    # RFC 9114 §6.2.1 / RFC 9204 §3.2.3: verify the server's own
    # SETTINGS and encoder-stream behavior, not just inbound validation.
    Case("server_static_qpack_settings","status",200),
    Case("server_static_qpack_no_encoder_updates","status",200),
]

BASE_REQUEST_FIELDS = [
    (b":method", b"GET"), (b":scheme", b"https"),
    (b":authority", b"localhost"), (b":path", b"/wire-test"),
]
BAD_REQUEST_FIELDS = {
    "missing_scheme": [item for item in BASE_REQUEST_FIELDS if item[0] != b":scheme"],
    "missing_path": [item for item in BASE_REQUEST_FIELDS if item[0] != b":path"],
    "duplicate_path": [*BASE_REQUEST_FIELDS, (b":path", b"/other")],
    "uppercase_header": [*BASE_REQUEST_FIELDS, (b"X-Custom", b"value")],
    "response_pseudo_in_request": [*BASE_REQUEST_FIELDS, (b":status", b"200")],
    "unknown_request_pseudo": [*BASE_REQUEST_FIELDS, (b":unknown", b"value")],
    "transfer_encoding_field": [*BASE_REQUEST_FIELDS, (b"transfer-encoding", b"chunked")],
    "invalid_content_length": [*BASE_REQUEST_FIELDS, (b"content-length", b"not-a-number")],
    "empty_method": [(b":method", b"") if key==b":method" else (key,value)
                     for key,value in BASE_REQUEST_FIELDS],
    "empty_scheme": [(b":scheme", b"") if key==b":scheme" else (key,value)
                     for key,value in BASE_REQUEST_FIELDS],
    "empty_path": [(b":path", b"") if key==b":path" else (key,value)
                   for key,value in BASE_REQUEST_FIELDS],
    "empty_authority": [(b":authority", b"") if key==b":authority" else (key,value)
                        for key,value in BASE_REQUEST_FIELDS],
    "duplicate_scheme": [*BASE_REQUEST_FIELDS, (b":scheme", b"https")],
    "authority_host_mismatch": [*BASE_REQUEST_FIELDS, (b"host", b"example.invalid")],
    "authority_userinfo": [(b":authority", b"user@localhost") if key==b":authority"
                           else (key,value) for key,value in BASE_REQUEST_FIELDS],
    "protocol_on_non_connect": [*BASE_REQUEST_FIELDS, (b":protocol", b"websocket")],
    "invalid_field_value_newline": [*BASE_REQUEST_FIELDS, (b"x-bad", b"line\nfeed")],
}

SETTINGS_CASE_VALUES = {
    "settings_h2_enable_push": (0x02, 1),
    "settings_h2_initial_window": (0x04, 65535),
    "settings_h2_max_frame": (0x05, 16384),
    "settings_unknown_grease": (0x21, 255),
    "settings_extended_connect_invalid_two": (0x08, 2),
    "settings_h3_datagram_invalid_two": (0x33, 2),
    "settings_extended_connect_zero": (0x08, 0),
    "settings_extended_connect_one": (0x08, 1),
    "settings_h3_datagram_zero": (0x33, 0),
    "settings_h3_datagram_one": (0x33, 1),
    "settings_h2_reserved_zero": (0x00, 0),
    "settings_h2_reserved_three": (0x03, 1),
}
QPACK_BAD_INSTRUCTIONS = {
    "qpack_decoder_section_ack_without_reference": b"\x03\x80",
    "qpack_decoder_positive_increment_zero_capacity": b"\x03\x01",
    "qpack_encoder_insert_at_zero_capacity": b"\x02\xc0\x01v",
    "qpack_encoder_duplicate_at_zero_capacity": b"\x02\x00",
}

async def check(case):
    cfg=QuicConfiguration(is_client=True,alpn_protocols=["h3"],verify_mode=ssl.CERT_NONE,server_name="localhost")
    async with connect(HOST,PORT,configuration=cfg,create_protocol=WireClient) as proto:
        q=proto._quic
        initial=(case.name not in ("unknown_before_settings", "settings_duplicate_known_id")
                 and case.name not in SETTINGS_CASE_VALUES)
        payload=b""
        name=case.name
        if name=="unpromised_cancel_push":payload=frame(3,b"\x00")
        elif name=="decreasing_max_push_id":payload=frame(13,b"\x06")+frame(13,b"\x05")
        elif name=="max_push_id_trailing_octet":payload=frame(13,b"\x01\x00")
        elif name=="settings_truncated_field":payload=frame(4,b"\x01")
        elif name=="duplicate_settings_frame":payload=frame(4)
        elif name=="settings_duplicate_known_id":payload=frame(4,b"\x01\x00\x01\x00")
        elif name=="duplicate_unknown_settings_id":payload=frame(4,b"\x40\x40\x00\x40\x40\x00")
        elif name=="unknown_before_settings":payload=frame(0x21)+frame(4)
        elif name=="unknown_frame_after_settings":payload=frame(0x21)
        elif name=="control_h2_priority_frame":payload=frame(0x02,b"\x00")
        elif name=="control_h2_ping_frame":payload=frame(0x06)
        elif name=="headers_on_control_stream":payload=frame(1,b"\x00\x00")
        elif name=="client_push_promise_on_control":payload=frame(5,b"\x00\x00\x00")
        elif name=="increasing_client_goaway":payload=frame(7,b"\x02")+frame(7,b"\x03")
        elif name=="valid_client_goaway":payload=frame(7,b"\x03")+frame(7,b"\x01")
        elif name=="max_push_id_increase":payload=frame(13,b"\x01")+frame(13,b"\x02")
        elif name in SETTINGS_CASE_VALUES:
            setting_id, setting_value=SETTINGS_CASE_VALUES[name]
            payload=frame(4,encode_uint_var(setting_id)+encode_uint_var(setting_value))
        control=proto.send_control(payload,initial=initial)
        stream=None
        extension_stream=None
        burst_streams=[]
        if name in ("ordinary_get","unknown_frame_after_settings","unknown_unidirectional_stream",
                    "unknown_unidirectional_stream_fin","qpack_encoder_zero_capacity",
                    "qpack_decoder_stream_cancel","te_trailers_allowed", "settings_unknown_grease",
                    "uni_fin_before_type", "uni_reset_before_type", "uni_fin_mid_type_varint",
                    "uni_reset_mid_type_varint", "unknown_uni_reset_after_type",
                    "settings_extended_connect_zero", "settings_extended_connect_one",
                    "settings_h3_datagram_zero", "settings_h3_datagram_one",
                    "server_static_qpack_settings", "server_static_qpack_no_encoder_updates",
                    "unnegotiated_webtransport_no_id", "unnegotiated_webtransport_partial_id",
                    "unnegotiated_webtransport_complete_id", "unnegotiated_grease_no_payload",
                    "qpack_encoder_multiple_zero_updates",
                    "qpack_decoder_fragmented_stream_cancel"):
            if name in ("unknown_unidirectional_stream","unknown_unidirectional_stream_fin"):
                uni=q.get_next_available_stream_id(True)
                q.send_stream_data(uni,b"\x21\x01\x02",end_stream=name.endswith("_fin"))
            elif name in ("uni_fin_before_type", "uni_reset_before_type",
                          "uni_fin_mid_type_varint", "uni_reset_mid_type_varint",
                          "unknown_uni_reset_after_type"):
                uni=q.get_next_available_stream_id(True)
                partial=b"\x40" if "mid_type" in name else (b"\x21" if "after_type" in name else b"")
                is_reset="reset" in name
                q.send_stream_data(uni,partial,end_stream=not is_reset)
                if is_reset:
                    proto.transmit()
                    await asyncio.sleep(.035)
                    q.reset_stream(uni,0x10c)
            elif name.startswith("unnegotiated_"):
                extension_stream=q.get_next_available_stream_id(True)
                if name=="unnegotiated_grease_no_payload":
                    extension=encode_uint_var(0x21)
                else:
                    extension=encode_uint_var(0x54)
                    if name.endswith("partial_id"):
                        extension+=b"\x40"
                    elif name.endswith("complete_id"):
                        extension+=b"\x00"
                q.send_stream_data(extension_stream,extension,end_stream=False)
            elif name=="qpack_encoder_zero_capacity":
                uni=q.get_next_available_stream_id(True)
                q.send_stream_data(uni,b"\x02\x20",end_stream=False)
            elif name=="qpack_decoder_stream_cancel":
                uni=q.get_next_available_stream_id(True)
                q.send_stream_data(uni,b"\x03\x40",end_stream=False)
            elif name=="qpack_encoder_multiple_zero_updates":
                uni=q.get_next_available_stream_id(True)
                q.send_stream_data(uni,b"\x02\x20\x20\x20",end_stream=False)
            elif name=="qpack_decoder_fragmented_stream_cancel":
                uni=q.get_next_available_stream_id(True)
                q.send_stream_data(uni,b"\x03\x7f",end_stream=False)
                proto.transmit()
                await asyncio.sleep(.035)
                q.send_stream_data(uni,b"\x01",end_stream=False)
            stream=proto.request(extra=[(b"te",b"trailers")] if name=="te_trailers_allowed" else ())
        elif name=="unnegotiated_webtransport_burst":
            for _ in range(6):
                uni=q.get_next_available_stream_id(True)
                burst_streams.append(uni)
                q.send_stream_data(uni,encode_uint_var(0x54),end_stream=False)
            stream=proto.request()
        elif name=="authorityless_scheme_empty_path":
            stream=proto.request(headers=[
                (b":method",b"GET"),(b":scheme",b"custom"),(b":path",b""),
            ])
        elif name=="host_without_authority":
            stream=proto.request(headers=[
                (b":method",b"GET"),(b":scheme",b"https"),
                (b":path",b"/wire-test"),(b"host",b"localhost"),
            ])
        elif name=="host_matches_authority":
            stream=proto.request(extra=[(b"host",b"localhost")])
        elif name=="cancel_partial_upload_then_get":
            aborted=q.get_next_available_stream_id(False)
            fields=[(b":method",b"POST"),(b":scheme",b"https"),
                    (b":authority",b"localhost"),(b":path",b"/wire-test"),
                    (b"content-length",b"131072")]
            _updates,payload=pylsqpack.Encoder().encode(aborted,fields)
            q.send_stream_data(aborted,frame(1,payload)+frame(0,b"x"*4096),end_stream=False)
            proto.transmit()
            await asyncio.sleep(.035)
            q.reset_stream(aborted,0x10c)
            stream=proto.request()
        elif name in BAD_REQUEST_FIELDS:
            stream=proto.request(headers=BAD_REQUEST_FIELDS[name])
        elif name=="duplicate_pseudo_method":
            stream=proto.request(headers=[(b":method",b"GET"),(b":method",b"GET"),
                (b":scheme",b"https"),(b":authority",b"localhost"),(b":path",b"/")])
        elif name=="pseudo_after_regular_field":
            stream=proto.request(headers=[(b":method",b"GET"),(b":scheme",b"https"),
                (b":authority",b"localhost"),(b"x-test",b"a"),(b":path",b"/")])
        elif name=="connection_specific_header":
            stream=proto.request(extra=[(b"connection",b"keep-alive")])
        elif name=="invalid_te":
            stream=proto.request(extra=[(b"te",b"gzip")])
        elif name=="content_length_mismatch":
            stream=proto.request(method=b"POST",extra=[(b"content-length",b"1")],body=b"ab")
        elif name=="content_length_zero_without_fin":
            stream=q.get_next_available_stream_id(False)
            fields=[(b":method",b"POST"),(b":scheme",b"https"),
                    (b":authority",b"localhost"),(b":path",b"/zero-early"),
                    (b"content-length",b"0")]
            _encoder, payload=pylsqpack.Encoder().encode(stream,fields)
            q.send_stream_data(stream,frame(1,payload)+frame(0,b"x"),end_stream=False)
        elif name in ("unknown_frame_in_request", "empty_trailer_section",
                      "trailer_pseudo_header", "trailer_pseudo_streaming",
                      "data_before_headers", "data_after_trailers",
                      "headers_after_trailers", "settings_on_request_stream"):
            stream=q.get_next_available_stream_id(False)
            method=b"GET" if name in ("unknown_frame_in_request", "empty_trailer_section") else b"POST"
            fields=[(b":method",method),(b":scheme",b"https"),
                    (b":authority",b"localhost"),(b":path",b"/wire-test")]
            if name.startswith("trailer_pseudo_"):
                # Check both eager and streamed uploads; each must validate FIN.
                trailer_body_size=65537 if name.endswith("streaming") else 1
                fields.append((b"content-length",str(trailer_body_size).encode()))
            encoder=pylsqpack.Encoder()
            _updates, initial_headers=encoder.encode(stream,fields)
            first=frame(1,initial_headers)
            if name=="data_before_headers":
                wire=frame(0,b"before")+first
            elif name=="settings_on_request_stream":
                wire=frame(4)+first
            elif name=="unknown_frame_in_request":
                wire=first+frame(0x21,b"extension")
            else:
                if name.startswith("trailer_pseudo_"):
                    trailer_fields=[(b":path",b"/invalid")]
                elif name=="empty_trailer_section":
                    trailer_fields=[]
                else:
                    trailer_fields=[(b"x-end",b"first")]
                _updates, trailing_headers=encoder.encode(stream,trailer_fields)
                wire=first
                if name.startswith("trailer_pseudo_"):
                    wire+=frame(0,b"x"*trailer_body_size)
                wire+=frame(1,trailing_headers)
                if name=="data_after_trailers":wire+=frame(0,b"after")
                if name=="headers_after_trailers":
                    _updates, second_trailer=encoder.encode(stream,[(b"x-end",b"second")])
                    wire+=frame(1,second_trailer)
            q.send_stream_data(stream,wire,end_stream=True)
        elif name in ("unknown_between_data_and_trailers", "unknown_after_trailers",
                      "two_data_frames", "trailer_connection_field"):
            stream=q.get_next_available_stream_id(False)
            encoder=pylsqpack.Encoder()
            _updates, initial_headers=encoder.encode(stream,[
                (b":method",b"POST"),(b":scheme",b"https"),
                (b":authority",b"localhost"),(b":path",b"/wire-test"),
                (b"content-length",b"2"),
            ])
            wire=frame(1,initial_headers)+frame(0,b"a")+frame(0,b"b")
            if name!="two_data_frames":
                if name=="unknown_between_data_and_trailers":
                    wire+=frame(0x21,b"extension")
                trailer_fields=[(b"connection",b"close")] if name=="trailer_connection_field" else [(b"x-end",b"ok")]
                _updates, trailer_headers=encoder.encode(stream,trailer_fields)
                wire+=frame(1,trailer_headers)
                if name=="unknown_after_trailers":
                    wire+=frame(0x21,b"extension")
            q.send_stream_data(stream,wire,end_stream=True)
        elif name in ("truncated_data_frame_fin", "truncated_headers_frame_fin"):
            stream=q.get_next_available_stream_id(False)
            if name=="truncated_headers_frame_fin":
                # Announced HEADERS payload has only two of its five octets.
                wire=encode_uint_var(1)+encode_uint_var(5)+b"\x00\x00"
            else:
                _updates, headers=pylsqpack.Encoder().encode(stream,[
                    (b":method",b"POST"),(b":scheme",b"https"),
                    (b":authority",b"localhost"),(b":path",b"/wire-test"),
                    (b"content-length",b"5"),
                ])
                wire=frame(1,headers)+encode_uint_var(0)+encode_uint_var(5)+b"abcd"
            q.send_stream_data(stream,wire,end_stream=True)
        elif name in ("client_push_promise_on_request", "client_goaway_on_request",
                      "client_max_push_id_on_request"):
            stream=q.get_next_available_stream_id(False)
            forbidden={
                "client_push_promise_on_request":frame(5,b"\x00\x00\x00"),
                "client_goaway_on_request":frame(7,b"\x00"),
                "client_max_push_id_on_request":frame(13,b"\x00"),
            }[name]
            _updates, headers=pylsqpack.Encoder().encode(stream,[
                (b":method",b"POST"),(b":scheme",b"https"),
                (b":authority",b"localhost"),(b":path",b"/wire-test"),
            ])
            q.send_stream_data(stream,frame(1,headers)+forbidden,end_stream=True)
        elif name in ("client_push_type_only", "client_push_partial_id"):
            uni=q.get_next_available_stream_id(True)
            q.send_stream_data(uni,b"\x01" if name.endswith("type_only") else b"\x01\x40",end_stream=False)
        elif name=="cancel_push_on_request_stream":
            stream=q.get_next_available_stream_id(False)
            q.send_stream_data(stream,frame(3,b"\x00"),end_stream=True)
        elif name=="client_created_push_stream_no_fin":
            uni=q.get_next_available_stream_id(True)
            q.send_stream_data(uni,b"\x01\x00",end_stream=False)
        elif name in ("qpack_encoder_table_capacity_exceeded","qpack_encoder_critical_fin",
                      "qpack_decoder_critical_fin","qpack_encoder_incomplete_fin",
                      "qpack_decoder_zero_increment"):
            uni=q.get_next_available_stream_id(True)
            data={
                "qpack_encoder_table_capacity_exceeded":b"\x02\x21",
                "qpack_encoder_critical_fin":b"\x02",
                "qpack_decoder_critical_fin":b"\x03",
                "qpack_encoder_incomplete_fin":b"\x02\x3f",
                "qpack_decoder_zero_increment":b"\x03\x00",
            }[name]
            q.send_stream_data(uni,data,end_stream=name!="qpack_encoder_table_capacity_exceeded" and name!="qpack_decoder_zero_increment")
        elif name in ("qpack_field_required_insert_count_nonzero","qpack_field_negative_base"):
            stream=q.get_next_available_stream_id(False)
            h=b"\x01\x00\xd1" if name.endswith("nonzero") else b"\x00\x80\xd1"
            q.send_stream_data(stream,frame(1,h),end_stream=True)
        elif name in QPACK_BAD_INSTRUCTIONS:
            uni=q.get_next_available_stream_id(True)
            q.send_stream_data(uni,QPACK_BAD_INSTRUCTIONS[name],end_stream=False)
        elif name=="qpack_encoder_fragmented_illegal_capacity":
            uni=q.get_next_available_stream_id(True)
            q.send_stream_data(uni,b"\x02\x3f",end_stream=False)
            proto.transmit()
            await asyncio.sleep(.035)
            q.send_stream_data(uni,b"\x00",end_stream=False)
        elif name in ("duplicate_qpack_encoder_stream", "duplicate_qpack_decoder_stream"):
            stream_type=b"\x02" if "encoder" in name else b"\x03"
            for _ in range(2):
                uni=q.get_next_available_stream_id(True)
                q.send_stream_data(uni,stream_type,end_stream=False)
        elif name in ("qpack_encoder_reset_after_settings", "qpack_decoder_reset_after_settings"):
            stream_type=b"\x02\x20" if "encoder" in name else b"\x03"
            uni=q.get_next_available_stream_id(True)
            q.send_stream_data(uni,stream_type,end_stream=False)
            stream=proto.request()
            proto.transmit()
            await proto.await_done(stream)
            assert proto.status(stream)==b"200",f"QPACK stream not admitted: {proto.error}"
            q.reset_stream(uni,0x10c)
        elif name=="duplicate_control_stream":
            duplicate=q.get_next_available_stream_id(True)
            q.send_stream_data(duplicate,b"\x00"+frame(4),end_stream=False)
        elif name=="control_stream_finish":
            q.send_stream_data(control,b"",end_stream=True)
        elif name=="control_stream_reset_after_settings":
            # Make the server process the control stream and SETTINGS before
            # reset; QUIC can discard STREAM bytes when RESET is simultaneous.
            stream=proto.request()
            proto.transmit()
            await proto.await_done(stream)
            assert proto.status(stream)==b"200",f"SETTINGS not processed: {proto.error}"
            q.reset_stream(control,0x10c)
        proto.transmit()
        if case.kind in ("status", "status_stop", "status_stops"):
            assert stream is not None
            await proto.await_done(stream)
            got=proto.status(stream)
            assert got==str(case.expected).encode(),f"status={got!r} reset={proto.resets} close={proto.error}"
            assert proto.error is None,proto.error
            if name.startswith("server_static_qpack_"):
                peer_uni=[]
                for sid,raw in proto.responses.items():
                    if sid%4==3 and raw:
                        buf=Buffer(data=raw)
                        peer_uni.append((buf.pull_uint_var(),buf))
                if name=="server_static_qpack_settings":
                    controls=[buf for kind,buf in peer_uni if kind==0]
                    assert len(controls)==1,f"expected one server control stream: {peer_uni}"
                    control_buf=controls[0]
                    assert control_buf.pull_uint_var()==4,"server SETTINGS was not first"
                    settings_buf=Buffer(data=control_buf.pull_bytes(control_buf.pull_uint_var()))
                    settings={}
                    while not settings_buf.eof():
                        key=settings_buf.pull_uint_var()
                        value=settings_buf.pull_uint_var()
                        assert key not in settings,f"duplicate outbound setting {key:#x}"
                        settings[key]=value
                    assert settings.get(1,0)==0 and settings.get(7,0)==0,settings
                else:
                    encoders=[buf for kind,buf in peer_uni if kind==2]
                    assert len(encoders)<=1,f"duplicate server QPACK encoder streams: {peer_uni}"
                    assert all(buf.eof() for buf in encoders),"server sent forbidden QPACK instructions at capacity 0"
            if case.kind=="status_stop":
                assert extension_stream is not None
                for _ in range(25):
                    if any(s==extension_stream for s,_ in proto.stops):
                        break
                    await asyncio.sleep(.018)
                codes=[code for s,code in proto.stops if s==extension_stream]
                assert 0x103 in codes,f"unnegotiated uni type was not promptly ignored: stops={proto.stops}"
            elif case.kind=="status_stops":
                assert len(burst_streams)==6
                for _ in range(25):
                    if all((s,0x103) in proto.stops for s in burst_streams):
                        break
                    await asyncio.sleep(.018)
                assert all((s,0x103) in proto.stops for s in burst_streams), (
                    f"unsupported streams held during bounded burst: {proto.stops}"
                )
            return {"status":got.decode(),"connection":"open"}
        if case.kind=="stream":
            assert stream is not None
            await proto.await_done(stream)
            reset_codes=[code for id,code in proto.resets if id==stream]
            assert case.expected in reset_codes,f"missing stream error {case.expected:#x}, reset={proto.resets}, stop={proto.stops}, conn={proto.error}"
            assert proto.error is None,f"one malformed request closed the QUIC connection: {proto.error}"
            survivor=proto.request()
            proto.transmit()
            await proto.await_done(survivor)
            assert proto.status(survivor)==b"200",(
                f"valid request failed after stream error: reset={proto.resets}, close={proto.error}"
            )
            return {"stream_error":hex(case.expected),"next_request":"200"}
        if case.kind=="connection":
            try:await asyncio.wait_for(proto.closed.wait(),timeout=TIMEOUT)
            except asyncio.TimeoutError:pass
            actual=proto.error[0] if proto.error else None
            assert actual==case.expected,f"expected conn error {case.expected:#x} got {proto.error}, streams={proto.resets}, stop={proto.stops}"
            return {"connection_error":hex(actual)}
        if case.kind=="stay":
            await asyncio.sleep(.16)
            assert proto.error is None,f"legal MAX_PUSH_ID closed connection: {proto.error}"
            return {"connection":"open"}
        if case.kind=="graceful":
            # RFC 9114 §5.2: GOAWAY itself doesn't close the connection,
            # but a server MAY immediately close after all accepted work is
            # finished, and SHOULD use H3_NO_ERROR (0x100).
            try:await asyncio.wait_for(proto.closed.wait(),timeout=.45)
            except asyncio.TimeoutError:pass
            actual=proto.error[0] if proto.error else None
            assert actual is None or actual==case.expected,f"unexpected graceful-close error {proto.error}"
            return {"connection":"open" if actual is None else "H3_NO_ERROR"}
        raise RuntimeError(case)

async def main():
    fails=[]
    for i,case in enumerate(CASES):
        try:
            actual=await asyncio.wait_for(check(case),timeout=TIMEOUT+3)
            print(json.dumps({"case":case.name,"result":"PASS","actual":actual}),flush=True)
        except Exception as e:
            fails.append((case.name,type(e).__name__,str(e)))
            print(json.dumps({"case":case.name,"result":"FAIL","detail":str(e)}),flush=True)
    print(json.dumps({"summary":{"total":len(CASES),"passed":len(CASES)-len(fails),"failed":len(fails),"failures":fails}}),flush=True)
    if fails:raise SystemExit(1)

if __name__=="__main__":
    asyncio.run(main())
