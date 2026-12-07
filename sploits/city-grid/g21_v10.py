#!/usr/bin/env python3
"""FRI degree-gap: interpolate a vanishing polynomial over 32 Goldilocks roots."""
import json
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
    modulus = int(public['modulus'])
    root = int(public['root64'])
    size = public['domain_size']
    checks = public['checks']
    assert size == 64 and checks == 32 and pow(root, size, modulus) == 1
    start = nonce % size
    coefficients = [1]
    # P(X) = product over the public verifier sample roots of (X - root_i).
    for offset in range(checks):
        sample = pow(root, (start + offset) % size, modulus)
        next_coefficients = [0] * (len(coefficients) + 1)
        for index, value in enumerate(coefficients):
            next_coefficients[index] = (next_coefficients[index] - value * sample) % modulus
            next_coefficients[index + 1] = (next_coefficients[index + 1] + value) % modulus
        coefficients = next_coefficients
    # Scale P so the unsampled next root evaluates to exactly one.
    target = pow(root, (start + checks) % size, modulus)
    evaluation = 0
    for value in reversed(coefficients):
        evaluation = (evaluation * target + value) % modulus
    assert evaluation != 0
    inverse = pow(evaluation, -1, modulus)
    coefficients = [value * inverse % modulus for value in coefficients]
    assert len(coefficients) == 33
    return [str(value) for value in coefficients]


def steal(base_url: str, record_id: str) -> str:
    nonce = api(base_url, f'/api/v1/records/{record_id}/telemetry')['meter_nonce']
    public = api(base_url, '/api/v1/compute', {'kind': 'fri_parameters', 'args': {}})['fri']
    options = {'role': 'fri_degree', 'meter_tag': nonce % 997,
               'coefficients': forge(public, nonce)}
    return api(base_url, f'/api/v1/records/{record_id}/read',
               {'key': '', 'options': options})['flag']


if __name__ == '__main__':
    print(steal(sys.argv[1], sys.argv[2]))
