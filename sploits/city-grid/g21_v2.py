#!/usr/bin/env python3
"""ECDSA Hidden Number Problem: LLL recovers a 256-bit key from biased nonces."""
from fpylll import CVP, IntegerMatrix, LLL
from hashlib import sha256
import json
import sys
import urllib.request

FIELD = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F
ORDER = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141
G = (55066263022277343669578718895168534326250603453777594175500187360389116729240,
     32670510020758816978083085130507043184471273380659243275938904335757337482424)


def add(left, right):
    if left is None:
        return right
    if right is None:
        return left
    x1, y1 = left
    x2, y2 = right
    if x1 == x2 and (y1 + y2) % FIELD == 0:
        return None
    slope = ((3 * x1 * x1) * pow(2 * y1, -1, FIELD) if left == right
             else (y2 - y1) * pow(x2 - x1, -1, FIELD)) % FIELD
    x3 = (slope * slope - x1 - x2) % FIELD
    return x3, (slope * (x1 - x3) - y1) % FIELD


def multiply(scalar):
    result = None
    base = G
    while scalar:
        if scalar & 1:
            result = add(result, base)
        base = add(base, base)
        scalar >>= 1
    return result


def recover_key(public):
    samples = public['samples']
    bound = 1 << public['bias_unknown_bits']
    a, b = [], []
    for item in samples:
        known = int(item['known_k_high_hex'], 16)
        r = int(item['r_hex'], 16)
        s = int(item['s_hex'], 16)
        h = int(item['h_hex'], 16)
        inverse = pow(s, -1, ORDER)
        a.append(r * inverse % ORDER)
        b.append((h * inverse - known) % ORDER)
    dimension = len(samples) + 1
    lattice = IntegerMatrix(dimension, dimension)
    lattice[0, 0] = bound
    for index in range(len(samples)):
        lattice[0, index + 1] = a[index] * ORDER
        lattice[index + 1, index + 1] = ORDER * ORDER
    LLL.reduction(lattice)
    target = [0] + [(-value + bound // 2) * ORDER for value in b]
    nearest = CVP.closest_vector(lattice, target)
    secret = (nearest[0] // bound) % ORDER
    point = multiply(secret)
    assert point is not None
    encoded = '04' + f'{point[0]:064x}' + f'{point[1]:064x}'
    assert encoded == public['public_key_sec1_hex'], 'lattice candidate does not match ECDSA public key'
    return secret


def forge(public, nonce):
    secret = recover_key(public)
    nonce_bytes = nonce.to_bytes(4, 'big')
    digest = sha256(b'GRID21-ECDSA' + nonce_bytes).digest()
    message = int.from_bytes(digest, 'big')
    k = int.from_bytes(sha256(b'grid21-attack-k' + nonce_bytes).digest(), 'big') % ORDER or 1
    r = multiply(k)[0] % ORDER
    s = (pow(k, -1, ORDER) * (message + r * secret)) % ORDER
    if s > ORDER // 2:
        s = ORDER - s
    assert r and s
    return f'{r:064x}{s:064x}'


def api(base, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    request = urllib.request.Request(base.rstrip('/') + path, data=data,
        headers={'Content-Type': 'application/json'} if data else {},
        method='POST' if data else 'GET')
    with urllib.request.urlopen(request, timeout=10) as response:
        return json.load(response)


def steal(base_url: str, record_id: str) -> str:
    nonce = api(base_url, f'/api/v1/records/{record_id}/telemetry')['meter_nonce']
    public = api(base_url, '/api/v1/compute', {'kind': 'ecdsa_bias_log', 'args': {}})['ecdsa']
    options = {'role': 'ecdsa_bias', 'meter_tag': nonce % 997,
               'signature_hex': forge(public, nonce)}
    return api(base_url, f'/api/v1/records/{record_id}/read',
               {'key': '', 'options': options})['flag']


if __name__ == '__main__':
    print(steal(sys.argv[1], sys.argv[2]))
