# Exchange Positions Implementation Plan

> **For agentic workers:** Use superpowers:subagent-driven-development or superpowers:executing-plans.

**Goal:** Show exchange-backed USDT perpetual positions and accelerate eligible closes with validated cached positions.

**Architecture:** Each configured perpetual account synchronizes via a separate read client with hourly REST snapshots. A shared read model exposes account status and position details to the authenticated console. Trading may reuse a snapshot only when the private stream and venue-specific ordering make it trustworthy.

**Tech Stack:** Go, CCXT, existing Go HTTP console and JavaScript.

- [x] Implement full Bybit and Binance position retrieval with fixture tests, including Bybit pagination and Portfolio Margin.
- [x] Add independent account snapshot synchronization and state storage. Verify concurrent update, failure, credential lifecycle and routing isolation.
- [x] Add the admin positions menu and authenticated endpoint. Verify empty, unavailable and stale accounts display distinctly.
- [x] Wire private stream updates and trading fallback where reliable, checking reconnects and pending fills.
- [x] Verify the GitHub build and downloaded artifacts, then document tested capabilities and rollout status.
