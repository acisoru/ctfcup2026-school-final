#!/usr/bin/env python3
"""Bellcore attack: one faulty CRT RSA signature factors a 512-bit modulus."""
import hashlib
import json
import math
import sys
import urllib.request


def api(base, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    request = urllib.request.Request(base.rstrip('/') + path, data=data,
        headers={'Content-Type': 'application/json'} if data else {},
        method='POST' if data else 'GET')
    with urllib.request.urlopen(request, timeout=10) as response:
        return json.load(response)


def forge(public, nonce):
    n = int(public['n_hex'], 16)
    e = public['e']
    message_fault = int(public['fault_message_hex'], 16)
    signature_fault = int(public['fault_signature_hex'], 16)
    factor = math.gcd(pow(signature_fault, e, n) - message_fault, n)
    assert 1 < factor < n and n % factor == 0, 'fault did not expose a factor'
    other = n // factor
    private = pow(e, -1, (factor - 1) * (other - 1))
    message = int.from_bytes(hashlib.sha256(b'GRID21-RSA' + nonce.to_bytes(4, 'big')).digest(), 'big')
    signature = pow(message, private, n)
    assert pow(signature, e, n) == message
    return f'{signature:0128x}'


def steal(base_url: str, record_id: str) -> str:
    nonce = api(base_url, f'/api/v1/records/{record_id}/telemetry')['meter_nonce']
    public = api(base_url, '/api/v1/compute', {'kind': 'rsa_fault_log', 'args': {}})['rsa']
    options = {'role': 'rsa_crt_fault', 'meter_tag': nonce % 997,
               'signature_hex': forge(public, nonce)}
    return api(base_url, f'/api/v1/records/{record_id}/read',
               {'key': '', 'options': options})['flag']


if __name__ == '__main__':
    print(steal(sys.argv[1], sys.argv[2]))
