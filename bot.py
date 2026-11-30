#!/usr/bin/env python3
"""Simple RFMP chatter bot — posts messages to instances via REST API."""

import argparse
import json
import threading
import time
import random
import urllib.request
import urllib.error

MESSAGES = [
    "hey everyone, testing this out",
    "anyone around?",
    "hello world",
    "just hanging out on the mesh",
    "anyone heard of this? pretty neat",
    "testing, testing, 1,2,3",
    "this is a bot chatter",
    "anyone on frequency?",
    "how's the band today?",
    "nice signal here",
]

CHANNEL = "general"


def post(url, body, author):
    payload = json.dumps({"channel": CHANNEL, "body": body, "author": author}).encode()
    req = urllib.request.Request(f"{url}/messages", data=payload,
                                 headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=5) as r:
            return r.status
    except Exception as e:
        print(f"  {author} error: {e}")
        return None


def loop(url, name, delay=(8, 18)):
    while True:
        body = random.choice(MESSAGES)
        status = post(url, body, name)
        if status:
            print(f"{name} -> {url}  '{body[:35]}'  [{status}]")
        time.sleep(random.uniform(*delay))


def main():
    parser = argparse.ArgumentParser(description="RFMP chatter bot")
    parser.add_argument("--ip", type=str, default=None,
                        help="Single IP to post to, e.g. 192.168.1.6:8080")
    parser.add_argument("--port", type=int, default=8080,
                        help="Port to use when --ip is given (default 8080)")
    parser.add_argument("--delay", type=float, default=None,
                        help="Seconds between messages (e.g. 10). Overrides default random range.")

    args = parser.parse_args()

    urls = []
    if args.ip:
        ip = args.ip.strip()
        # If the user already included a port (host:port), honor it;
        # otherwise append the --port value (default 8080).
        if ":" in ip:
            host_port = ip
        else:
            host_port = f"{ip}:{args.port}"
        urls.append({"url": f"http://{host_port}", "name": f"BOT-{host_port}"})
    else:
        urls = [
            {"url": "http://192.168.1.6:8080", "name": "BOT1"},
            {"url": "http://192.168.1.12:8080", "name": "BOT2"},
        ]

    for inst in urls:
        url = inst["url"]
        name = inst["name"]
        d = (args.delay, args.delay) if args.delay else (8, 18)
        threading.Thread(target=loop, args=(url, name, d), daemon=True).start()
        print(f"{name} started on {url}")

    try:
        while True:
            time.sleep(60)
    except KeyboardInterrupt:
        print("\nbye")


if __name__ == "__main__":
    main()
