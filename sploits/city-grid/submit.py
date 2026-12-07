"""Skipper's actual flag submission HTTP wire format."""
import json
import urllib.request


def submit(skipper_url, team_token, flag):
    req = urllib.request.Request(skipper_url.rstrip("/") + "/api/v1/flags",
        data=json.dumps([flag]).encode(), method="POST",
        headers={"Content-Type": "application/json", "X-Team-Token": team_token})
    with urllib.request.urlopen(req, timeout=5) as response:
        return json.load(response)
