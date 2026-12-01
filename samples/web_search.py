#!/usr/bin/env python3
"""Run a Google search whose query comes from a one-shot agent-pwd fill handle.

Usage:
  agent-pwd fill apply --handle <h> -- \
    python3 web_search.py [--url URL] [--input-selector SEL] [--result-selector SEL] [--headless]

Needs Playwright: `pip install playwright && playwright install chromium`.

This is the browser half of the fill flow: agent-pwd never drives a browser, so a
trusted child process receives the value through AGENT_PWD_FILL and types it into
the page. Here the value plays the part of the secret -- the search query is typed
but never printed, exactly as a password would be. Swap the selectors and use
`--field password` to drive a real login form.
"""
import argparse
import os
import sys

from playwright.sync_api import TimeoutError as PlaywrightTimeoutError
from playwright.sync_api import sync_playwright

# Google serves this interstitial to browsers it considers automated.
BLOCK_MARKERS = ("/sorry/", "consent.google.com")


def parse_args(argv=None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", default="https://www.google.com/", help="page to search on")
    parser.add_argument("--input-selector", default='textarea[name="q"]', help="search box selector")
    parser.add_argument("--result-selector", default="h3", help="selector for result headings")
    parser.add_argument(
        "--headless",
        action="store_true",
        help="run without a visible window (for CI or a machine with no display); "
        "by default the browser is shown so you can watch the fill happen",
    )
    return parser.parse_args(argv)


def main() -> int:
    args = parse_args()

    query = os.environ.get("AGENT_PWD_FILL")
    if not query:
        print("run this script through `agent-pwd fill apply --handle <h> -- ...`", file=sys.stderr)
        return 2

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=args.headless)
        try:
            page = browser.new_page()
            page.goto(args.url, wait_until="domcontentloaded")
            page.fill(args.input_selector, query)
            page.press(args.input_selector, "Enter")

            results = page.locator(args.result_selector)
            try:
                # `agent-pwd fill apply` kills a child after 30 seconds, so there
                # is no room to wait for a human to solve anything here.
                results.first.wait_for(timeout=15_000)
            except PlaywrightTimeoutError:
                if any(marker in page.url for marker in BLOCK_MARKERS):
                    print(
                        "Google answered with a consent page or a CAPTCHA, which it often does for "
                        "an automated browser. The fill flow worked: the value was typed and "
                        "submitted. Point --url/--input-selector/--result-selector at a site that "
                        "allows automation to see the results, e.g.\n"
                        "  --url https://en.wikipedia.org/ "
                        "--input-selector 'input[name=\"search\"]' --result-selector h1",
                        file=sys.stderr,
                    )
                else:
                    print(f"no element matched {args.result_selector!r} at {page.url}", file=sys.stderr)
                return 1

            print("title:", page.title())
            print("url:", page.url)
            headings = [h.strip() for h in results.all_inner_texts() if h.strip()]
            print("results found:", len(headings))
            for heading in headings[:3]:
                print("  -", heading)
        finally:
            browser.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
