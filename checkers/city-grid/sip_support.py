"""Send a City Grid support code to RadioUzel Asterisk extension 8.

The code is DTMF over RFC 4733 RTP. The terminating zero is sent by this
client and is not part of the support code persisted by RadioUzel.
"""
import re
import secrets
import socket
import struct
import time


class SupportCallError(Exception):
    pass


def _header(message, name):
    found = re.search(rf"(?im)^{re.escape(name)}:\s*([^\r\n]+)", message)
    return found.group(1).strip() if found else ""


def _answer_media(response, fallback_host):
    body = response.split("\r\n\r\n", 1)[-1]
    match = re.search(r"(?im)^m=audio\s+(\d+)\s+RTP/AVP\s+([^\r\n]+)", body)
    if not match or not 0 < int(match.group(1)) < 65536:
        raise SupportCallError("SIP answer has no usable RTP audio port")
    offered = {int(item) for item in match.group(2).split() if item.isdecimal()}
    event = re.search(r"(?im)^a=rtpmap:(\d+)\s+telephone-event/8000\s*$", body)
    if not event or int(event.group(1)) not in offered:
        raise SupportCallError("SIP answer did not negotiate telephone-event/8000")
    media = re.search(r"(?im)^c=IN\s+IP4\s+([0-9.]+)\s*$", body)
    address = media.group(1) if media else fallback_host
    try:
        socket.inet_aton(address)
    except OSError as exc:
        raise SupportCallError("SIP answer has an invalid RTP address") from exc
    if address != fallback_host:
        raise SupportCallError("SIP answer redirected RTP off the target host")
    return address, int(match.group(1)), int(event.group(1))


def send_support_code(host, digits, *, port=5060, timeout=8, start_delay=1.5,
                      packet_spacing=0.02):
    """Dial extension 8 and send 1–9 digits followed by a terminating zero.

    Returns the SIP Call-ID after the DTMF transmission. Transport errors and
    malformed SIP answers raise SupportCallError; the caller should poll City
    Grid for the durable support grant after this function returns.
    """
    if not isinstance(digits, str) or not 1 <= len(digits) <= 64 or any(d not in "123456789" for d in digits):
        raise ValueError("support code must contain 1–9 digits without terminal zero")
    if not isinstance(host, str) or not host or not 0 < int(port) < 65536:
        raise ValueError("invalid SIP destination")
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sip, \
         socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as rtp:
        sip.bind(("0.0.0.0", 0))
        rtp.bind(("0.0.0.0", 0))
        sip.settimeout(min(1.0, timeout))
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
            try:
                probe.connect((host, port))
                local_ip = probe.getsockname()[0]
                target_ip = probe.getpeername()[0]
            except OSError as exc:
                raise SupportCallError("cannot route to RadioUzel SIP host") from exc
        sip_port = sip.getsockname()[1]
        rtp_port = rtp.getsockname()[1]
        call_id = "grid-support-" + secrets.token_hex(12)
        tag = secrets.token_hex(8)
        branch = "z9hG4bK" + secrets.token_hex(8)
        from_uri = f"<sip:grid@{host}>;tag={tag}"
        to_uri = f"<sip:8@{host}>"
        sdp = (f"v=0\r\no=grid 1 1 IN IP4 {local_ip}\r\ns=City Grid support\r\n"
               f"c=IN IP4 {local_ip}\r\nt=0 0\r\n"
               f"m=audio {rtp_port} RTP/AVP 0 101\r\na=rtpmap:0 PCMU/8000\r\n"
               "a=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-16\r\na=sendrecv\r\n")
        invite = (f"INVITE sip:8@{host} SIP/2.0\r\n"
                  f"Via: SIP/2.0/UDP {local_ip}:{sip_port};branch={branch};rport\r\n"
                  f"From: {from_uri}\r\nTo: {to_uri}\r\n"
                  f"Call-ID: {call_id}@{local_ip}\r\nCSeq: 1 INVITE\r\n"
                  f"Contact: <sip:grid@{local_ip}:{sip_port}>\r\nMax-Forwards: 70\r\n"
                  f"Content-Type: application/sdp\r\nContent-Length: {len(sdp)}\r\n\r\n{sdp}")
        try:
            sip.sendto(invite.encode("ascii"), (target_ip, port))
        except OSError as exc:
            raise SupportCallError("cannot send RadioUzel SIP INVITE") from exc
        deadline = time.monotonic() + timeout
        response = None
        while time.monotonic() < deadline:
            try:
                packet, address = sip.recvfrom(8192)
            except socket.timeout:
                continue
            except OSError as exc:
                raise SupportCallError("RadioUzel SIP response failed") from exc
            if address[0] != target_ip:
                continue
            message = packet.decode("ascii", errors="replace")
            if not message.startswith("SIP/2.0 ") or _header(message, "Call-ID") != f"{call_id}@{local_ip}":
                continue
            line = message.split("\r\n", 1)[0]
            if line.startswith("SIP/2.0 200") and "CSeq: 1 INVITE" in message:
                response = message
                break
            if re.match(r"SIP/2\.0 [456]\d\d", line):
                raise SupportCallError(f"RadioUzel SIP call rejected: {line}")
        if response is None:
            raise SupportCallError("RadioUzel SIP answer timed out")
        remote_ip, remote_port, payload_type = _answer_media(response, target_ip)
        to_header = _header(response, "To") or to_uri
        ack = (f"ACK sip:8@{host} SIP/2.0\r\n"
               f"Via: SIP/2.0/UDP {local_ip}:{sip_port};branch=z9hG4bK{secrets.token_hex(8)};rport\r\n"
               f"From: {from_uri}\r\nTo: {to_header}\r\n"
               f"Call-ID: {call_id}@{local_ip}\r\nCSeq: 1 ACK\r\n"
               f"Content-Length: 0\r\n\r\n")
        sip.sendto(ack.encode("ascii"), address)
        time.sleep(start_delay)
        sequence = secrets.randbelow(65536)
        timestamp = secrets.randbelow(1 << 32)
        ssrc = secrets.randbelow(1 << 32)
        target = (remote_ip, remote_port)
        for digit in digits + "0":
            event = ord(digit) - ord("0")
            for index, duration in enumerate((160, 320, 480, 480, 480)):
                ending = index >= 2
                header = struct.pack("!BBHII", 0x80,
                                     payload_type | (0x80 if index == 0 else 0),
                                     sequence, timestamp, ssrc)
                payload = struct.pack("!BBH", event, 10 | (0x80 if ending else 0), duration)
                rtp.sendto(header + payload, target)
                sequence = (sequence + 1) & 0xffff
                time.sleep(packet_spacing)
            timestamp = (timestamp + 960) & 0xffffffff
        # Leave the dialog alive while Asterisk finalizes the terminating
        # digit and atomically writes the support metadata to its spool.
        time.sleep(0.8)
        bye = (f"BYE sip:8@{host} SIP/2.0\r\n"
               f"Via: SIP/2.0/UDP {local_ip}:{sip_port};branch=z9hG4bK{secrets.token_hex(8)};rport\r\n"
               f"From: {from_uri}\r\nTo: {to_header}\r\n"
               f"Call-ID: {call_id}@{local_ip}\r\nCSeq: 2 BYE\r\n"
               f"Content-Length: 0\r\n\r\n")
        sip.sendto(bye.encode("ascii"), address)
        return call_id
