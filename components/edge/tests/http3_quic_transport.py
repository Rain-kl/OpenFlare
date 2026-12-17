"""Finite independent QUIC v1 transport/TLS/packet-recovery checks for Edge.

All UDP endpoints are loopback-only. No sustained load, no mutation of live
infrastructure. Run against the RFC acceptance fixture via H3_WIRE_PORT.
This checks Edge/Quinn integration; it does not certify Quinn's full RFC
9000/9001/9002 state space.
"""
import asyncio
import json
import socket
import ssl
import time

from aioquic.asyncio.client import connect
from aioquic.buffer import Buffer
from aioquic.quic.configuration import QuicConfiguration
from aioquic.quic.connection import QuicConnection
from aioquic.quic.events import HandshakeCompleted
from aioquic.tls import Epoch

from http3_wire_vectors import HOST, PORT, WireClient


class ObservedClient(WireClient):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.handshake = None

    def quic_event_received(self, event):
        if isinstance(event, HandshakeCompleted):
            self.handshake = event
        super().quic_event_received(event)


def configuration(alpn=("h3",), server_name="localhost", verify=ssl.CERT_NONE):
    return QuicConfiguration(
        is_client=True,
        alpn_protocols=list(alpn) if alpn is not None else None,
        server_name=server_name,
        verify_mode=verify,
    )


async def checked_get(client):
    stream = client.request()
    client.transmit()
    await client.await_done(stream, seconds=3)
    response = client.status(stream)
    assert response == b"200", (
        f"QUIC request failed after transport transition: "
        f"status={response!r}, resets={client.resets}, close={client.error}"
    )


QUIC_PAYLOAD = bytes(range(256)) * 1024


def start_payload_get(client):
    return client.request(headers=[
        (b":method", b"GET"), (b":scheme", b"https"),
        (b":authority", b"localhost"), (b":path", b"/quic-payload"),
    ])


def check_payload_body(client, stream):
    assert client.status(stream) == b"200", (
        f"transport response invalid: status={client.status(stream)}, "
        f"resets={client.resets}, close={client.error}"
    )
    buffer = Buffer(data=client.responses[stream])
    body = bytearray()
    while not buffer.eof():
        frame_type = buffer.pull_uint_var()
        frame_size = buffer.pull_uint_var()
        payload = buffer.pull_bytes(frame_size)
        if frame_type == 0:
            body.extend(payload)
    assert body == QUIC_PAYLOAD, (
        f"QUIC response DATA corrupted or incomplete: {len(body)} bytes, "
        f"expected {len(QUIC_PAYLOAD)}"
    )
    return len(body)


async def checked_payload_get(client):
    stream = start_payload_get(client)
    client.transmit()
    await client.await_done(stream, seconds=4)
    return check_payload_body(client, stream)


async def checked_handshake():
    async with connect(HOST, PORT, configuration=configuration(), create_protocol=ObservedClient) as client:
        assert client.handshake is not None, "QUIC handshake not confirmed"
        assert client.handshake.alpn_protocol == "h3", client.handshake
        assert client.handshake.early_data_accepted is False, client.handshake
        await checked_get(client)
        return {"alpn": client.handshake.alpn_protocol, "request": 200}


async def checked_retry():
    async with connect(HOST, PORT, configuration=configuration(), create_protocol=ObservedClient) as client:
        retries = client._quic._retry_count
        assert retries == 1, f"server did not enforce a single address-validation Retry: {retries}"
        await checked_get(client)
        return {"retry_count": retries, "request": 200}


async def rejected_handshake(alpn=("h2",), server_name="localhost", verify=ssl.CERT_NONE):
    seen = []

    def make_client(*args, **kwargs):
        protocol = ObservedClient(*args, **kwargs)
        seen.append(protocol)
        return protocol

    try:
        async with connect(
            HOST, PORT,
            configuration=configuration(alpn, server_name, verify),
            create_protocol=make_client,
        ):
            raise AssertionError("an unsupported TLS identity/ALPN completed a QUIC handshake")
    except ConnectionError:
        assert seen, "no QUIC/TLS handshake was attempted"
        error = seen[0].error
        assert error is not None, "handshake error had no QUIC termination event"
        return {"close_code": hex(error[0]), "reason": error[1][:95]}


async def checked_key_update():
    async with connect(HOST, PORT, configuration=configuration(), create_protocol=ObservedClient) as client:
        await checked_get(client)
        quic = client._quic
        crypto = quic._cryptos[Epoch.ONE_RTT]
        initial_phase = crypto.key_phase
        quic.request_key_update()
        assert crypto.key_phase != initial_phase, "client did not initiate a 1-RTT key phase change"
        await checked_get(client)
        return {"initial_key_phase": initial_phase, "updated_key_phase": crypto.key_phase, "requests": 2}


async def checked_cid_rotation():
    async with connect(HOST, PORT, configuration=configuration(), create_protocol=ObservedClient) as client:
        await checked_get(client)
        quic = client._quic
        for _ in range(20):
            if quic._peer_cid_available:
                break
            await asyncio.sleep(.025)
        assert quic._peer_cid_available, "server did not issue a replacement QUIC connection ID"
        initial_cid = quic._peer_cid.cid
        quic.change_connection_id()
        assert quic._peer_cid.cid != initial_cid, "CID did not rotate"
        await checked_get(client)
        return {"cid_rotated": True, "requests": 2}


def initial_datagram():
    # Build a real encrypted QUIC Initial with aioquic, not synthetic junk.
    config = configuration()
    conn = QuicConnection(configuration=config)
    now = time.time()
    conn.connect((HOST, PORT), now=now)
    packets = conn.datagrams_to_send(now=now)
    assert packets, "aioquic did not produce the Initial"
    initial, _destination = packets[0]
    assert len(initial) >= 1200 and initial[0] & 0x80 and initial[1:5] == bytes((0, 0, 0, 1))
    return initial


def udp_round_trip(payload, deadline=.40):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.bind((HOST, 0))
        sock.settimeout(deadline)
        sock.sendto(payload, (HOST, PORT))
        try:
            return sock.recvfrom(1500)[0]
        except socket.timeout:
            return None


def collect_unvalidated_first_flight(initial):
    # No second Initial/token is sent: the server cannot validate this address.
    replies=[]
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as sock:
        sock.bind((HOST,0))
        sock.settimeout(.35)
        sock.sendto(initial,(HOST,PORT))
        try:
            reply,_=sock.recvfrom(1500)
        except socket.timeout:
            return replies
        replies.append(reply)
        sock.settimeout(.09)
        while True:
            try:
                reply,_=sock.recvfrom(1500)
            except socket.timeout:
                break
            replies.append(reply)
    return replies


async def checked_prevalidation_amplification():
    initial=initial_datagram()
    replies=await asyncio.to_thread(collect_unvalidated_first_flight,initial)
    assert replies, "no QUIC Retry on an unvalidated address"
    assert any(reply[0]&0xf0==0xf0 and reply[1:5]==bytes((0,0,0,1)) for reply in replies), (
        f"unvalidated Initial did not receive QUIC v1 Retry: {[r[:5].hex() for r in replies]}"
    )
    sent=sum(len(reply) for reply in replies)
    assert sent <= 3*len(initial), (
        f"server amplification exceeded the RFC 9000 3x pre-validation budget: {sent}/{len(initial)}"
    )
    return {"client_bytes":len(initial), "server_bytes":sent, "max_factor":3}


async def checked_version_negotiation():
    initial = bytearray(initial_datagram())
    dcid_len = initial[5]
    dcid = bytes(initial[6:6 + dcid_len])
    scid_len_pos = 6 + dcid_len
    scid_len = initial[scid_len_pos]
    scid = bytes(initial[scid_len_pos + 1:scid_len_pos + 1 + scid_len])
    initial[1:5] = (0xFACE_B00C).to_bytes(4, "big")
    response = await asyncio.to_thread(udp_round_trip, initial)
    assert response is not None, "server did not negotiate an unsupported QUIC version"
    assert response[0] & 0x80 and response[1:5] == bytes(4), (
        f"not a QUIC Version Negotiation packet: {response[:16].hex()}"
    )
    peer_dcid_len = response[5]
    peer_dcid = response[6:6 + peer_dcid_len]
    peer_scid_len_pos = 6 + peer_dcid_len
    peer_scid_len = response[peer_scid_len_pos]
    peer_scid = response[peer_scid_len_pos + 1:peer_scid_len_pos + 1 + peer_scid_len]
    assert peer_dcid == scid and peer_scid == dcid, "Version Negotiation CIDs not echoed"
    versions_data = response[peer_scid_len_pos + 1 + peer_scid_len:]
    assert len(versions_data) >= 4 and len(versions_data) % 4 == 0
    versions = [int.from_bytes(versions_data[i:i+4], "big") for i in range(0, len(versions_data), 4)]
    assert 1 in versions, f"no QUIC v1 offered: {versions}"
    return {"version_negotiation": True, "advertised_v1": True}


async def checked_undersized_initial():
    initial = initial_datagram()
    reply = await asyncio.to_thread(udp_round_trip, initial[:900])
    assert reply is None, "server responded to an undersized (<1200 B) Initial datagram"
    return {"undersized_initial_discarded": True}


class DropOneRelay(asyncio.DatagramProtocol):
    def __init__(self, drop_direction):
        self.target = (HOST, PORT)
        self.drop_direction = drop_direction
        self.client = None
        self.transport = None
        self.dropped = 0
        self.forwarded = 0

    def connection_made(self, transport):
        self.transport = transport

    def datagram_received(self, data, sender):
        incoming_from_server = sender == self.target
        if not incoming_from_server:
            self.client = sender
        if (self.dropped == 0
                and incoming_from_server == (self.drop_direction == "server")):
            self.dropped += 1
            return
        destination = self.client if incoming_from_server else self.target
        if destination is not None:
            self.transport.sendto(data, destination)
            self.forwarded += 1


async def checked_single_packet_loss(direction):
    loop = asyncio.get_running_loop()
    relay = DropOneRelay(direction)
    transport, _ = await loop.create_datagram_endpoint(
        lambda: relay, local_addr=(HOST, 0)
    )
    try:
        local_port = transport.get_extra_info("sockname")[1]
        async with connect(
            HOST, local_port, configuration=configuration(),
            create_protocol=ObservedClient,
        ) as client:
            await checked_get(client)
        assert relay.dropped == 1 and relay.forwarded > 0, (
            f"loss probe did not exercise the requested direction: {relay.__dict__}"
        )
        return {"dropped": relay.dropped, "direction": direction, "request": 200}
    finally:
        transport.close()


class ApplicationFaultRelay(DropOneRelay):
    """After TLS/QUIC setup, drop or reorder real 1-RTT UDP datagrams."""

    def __init__(self, direction, reorder=False):
        super().__init__(direction)
        self.armed = False
        self.reorder = reorder
        self.held = None
        self.reordered = 0
        self.fault_bytes = 0

    def datagram_received(self, data, sender):
        from_server = sender == self.target
        if not from_server:
            self.client = sender
        destination = self.client if from_server else self.target
        if destination is None:
            return
        matching = from_server == (self.drop_direction == "server")
        short_header = bool(data) and not (data[0] & 0x80)
        if self.armed and matching and short_header:
            if self.reorder:
                if self.held is None:
                    self.held = data
                    return
                self.transport.sendto(data, destination)
                self.transport.sendto(self.held, destination)
                self.forwarded += 2
                self.reordered += 1
                self.fault_bytes = len(self.held)
                self.held = None
                self.armed = False
                return
            self.dropped = 1
            self.fault_bytes = len(data)
            self.armed = False
            return
        self.transport.sendto(data, destination)
        self.forwarded += 1


async def checked_application_packet_fault(direction="server", reorder=False):
    loop = asyncio.get_running_loop()
    relay = ApplicationFaultRelay(direction, reorder)
    transport, _ = await loop.create_datagram_endpoint(
        lambda: relay, local_addr=(HOST, 0),
    )
    try:
        port = transport.get_extra_info("sockname")[1]
        async with connect(
            HOST, port, configuration=configuration(),
            create_protocol=ObservedClient,
        ) as client:
            await checked_get(client)
            # Inject the fault only AFTER the handshake and a complete request.
            relay.armed = True
            size = await checked_payload_get(client)
            await checked_get(client)
        assert not relay.armed and relay.fault_bytes > 0, (
            f"no post-handshake 1-RTT fault injected: {vars(relay)}"
        )
        if reorder:
            assert relay.reordered == 1 and relay.held is None, (
                f"packet reordering not exercised: {vars(relay)}"
            )
        else:
            assert relay.dropped == 1, f"packet was not discarded: {vars(relay)}"
        return {
            "direction": direction, "reordered": bool(relay.reordered),
            "dropped": relay.dropped, "fault_bytes": relay.fault_bytes,
            "response_bytes": size, "followup": 200,
        }
    finally:
        transport.close()


async def checked_receive_credit_and_multiplex():
    cfg = configuration()
    cfg.max_data = 32768
    cfg.max_stream_data = 8192
    async with connect(HOST, PORT, configuration=cfg, create_protocol=ObservedClient) as client:
        large = start_payload_get(client)
        small = client.request()
        client.transmit()
        await client.await_done(small, seconds=4)
        assert client.status(small) == b"200", (
            f"independent GET stalled during flow-controlled response: {client.error}"
        )
        await client.await_done(large, seconds=5)
        size = check_payload_body(client, large)
        # aioquic removes fully received streams from its internal registry.
        # Completing DATA well beyond the initially advertised per-stream
        # limit proves the peer received replenished MAX_STREAM_DATA credit;
        # do not dereference the already-retired stream state.
        connection_credit = client._quic._local_max_data.value
        assert size > cfg.max_stream_data and size > cfg.max_data
        assert connection_credit > cfg.max_data, (
            f"connection receive-credit window was not replenished: {connection_credit}"
        )
        await checked_get(client)
        return {
            "body_bytes": size, "initial_stream_credit": cfg.max_stream_data,
            "initial_connection_credit": cfg.max_data,
            "final_connection_credit": connection_credit,
            "parallel_get": 200, "followup": 200,
        }


CASES = [
    ("quic_v1_tls13_h3_handshake", checked_handshake),
    ("quic_retry_address_validation", checked_retry),
    ("quic_prevalidation_amplification_budget", checked_prevalidation_amplification),
    ("quic_version_negotiation", checked_version_negotiation),
    ("quic_undersized_initial", checked_undersized_initial),
    ("tls_h2_alpn_rejected", lambda: rejected_handshake(("h2",))),
    ("tls_no_alpn_rejected", lambda: rejected_handshake(None)),
    ("tls_untrusted_certificate_rejected", lambda: rejected_handshake(("h3",), verify=ssl.CERT_REQUIRED)),
    ("tls_unknown_server_name_rejected", lambda: rejected_handshake(("h3",), server_name="unknown.invalid")),
    ("quic_1rtt_key_update", checked_key_update),
    ("quic_connection_id_rotation", checked_cid_rotation),
    ("quic_initial_packet_loss_recovery", lambda: checked_single_packet_loss("client")),
    ("quic_retry_packet_loss_recovery", lambda: checked_single_packet_loss("server")),
    ("quic_1rtt_client_packet_loss_recovery", lambda: checked_application_packet_fault("client")),
    ("quic_1rtt_server_packet_loss_recovery", lambda: checked_application_packet_fault("server")),
    ("quic_1rtt_server_packet_reordering", lambda: checked_application_packet_fault("server", reorder=True)),
    ("quic_small_window_flow_control_multiplex", checked_receive_credit_and_multiplex),
]


async def main():
    failures = []
    for name, run in CASES:
        try:
            result = await asyncio.wait_for(run(), timeout=9)
            print(json.dumps({"case": name, "result": "PASS", "actual": result}), flush=True)
        except Exception as exc:
            failures.append([name, type(exc).__name__, str(exc)])
            print(json.dumps({"case": name, "result": "FAIL", "detail": str(exc)}), flush=True)
    total = len(CASES)
    print(json.dumps({"summary": {
        "total": total, "passed": total - len(failures), "failed": len(failures),
        "failures": failures,
    }}), flush=True)
    if failures:
        raise SystemExit(1)


if __name__ == "__main__":
    asyncio.run(main())
