"""Exercise credit readback and lazy request charges with local fixtures only."""

import argparse
import json
from pathlib import Path
import threading
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from console_interactions_browser import Fixture, account, answer, assets_server


class CreditFixture(Fixture):
    provider_reads = 0
    wallet_reads = 0
    detail_reads = 0

    def route(self, route):
        url = urlsplit(route.request.url)
        if url.hostname != '127.0.0.1':
            return super().route(route)
        if url.path == '/api/workbench/providers':
            self.provider_reads += 1
            first = self.provider_reads == 1
            providers = [dict(id=name, name=label, catalog_scope=scope, accounts=dict(total=1, enabled=1)) for name, label, scope in (
                ('workbuddy', 'WorkBuddy', 'provider'), ('trae', 'Trae', 'provider'),
                ('autoclaw', 'AutoClaw', 'account'), ('doubao', 'Doubao', 'account'),
            )]
            providers[2]['credit_totals'] = dict(accounts=1, ok=0, unknown=1) if first else dict(accounts=1, ok=1, remain=42, expiring=3, complete=True)
            return answer(route, dict(providers=providers))
        if url.path == '/api/state':
            workbuddy = dict(account('fixture-workbuddy', 'workbuddy'), credits=dict(remain=14, expiring=0))
            trae = dict(account('fixture-trae', 'trae'), realm='trae', credits=dict(remain=7))
            return answer(route, dict(accounts=[workbuddy, trae]))
        if url.path == '/api/workbench/accounts':
            self.wallet_reads += 1
            credit = dict(pending=True) if self.wallet_reads == 1 else dict(remain=42, expiring=3, expiring_text='明天到期')
            return answer(route, dict(accounts=[dict(account('fixture-wallet', 'autoclaw'), credits=credit)]))
        if url.path == '/api/requests':
            row = dict(request_id='fixture-request', model='fixture:model', status='success', attempt_count=2,
                       upstream_started=True, credit=0, missing_credit_attempts=1)
            return answer(route, dict(items=[row], total=1))
        if url.path == '/api/requests/fixture-request':
            self.detail_reads += 1
            return answer(route, dict(record=dict(request_id='fixture-request', attempts=[dict(number=1, credit=0), dict(number=2, credit=None)])))
        return super().route(route)


def exercise(browser, base):
    fixture = CreditFixture(browser, base)
    try:
        page = fixture.page
        page.goto(base + '/#overview')
        section = page.locator('#overview-provider-credits')
        expect(section.locator('[data-credit-provider="workbuddy"]')).to_contain_text('余额 14')
        expect(section.locator('[data-credit-provider="trae"]')).to_contain_text('临期 未知')
        expect(section.locator('[data-credit-provider="autoclaw"]')).to_contain_text('临期 3')
        expect(section.locator('[data-credit-provider="doubao"]')).to_have_count(0)
        assert fixture.provider_reads == 2

        page.locator('#navigation a[href="#accounts"]').click()
        page.locator('#account-provider [data-provider-choice="autoclaw"]').click()
        expect(page.locator('#account-credit-summary')).to_contain_text('42')
        expect(page.locator('[data-credit-account="fixture-wallet"]')).to_contain_text('明天到期')
        assert fixture.wallet_reads == 2

        page.locator('#navigation a[href="#logs"]').click()
        row = page.locator('[data-request-row="0"]')
        expect(row).to_contain_text('0 部分上报')
        assert fixture.detail_reads == 0
        row.locator('[data-action="request-expand"]').click()
        attempts = page.locator('[data-request-attempt-credit]')
        expect(attempts).to_contain_text('第 1 次：0')
        expect(attempts).to_contain_text('第 2 次：上游未上报')
        assert fixture.detail_reads == 1
        assert not fixture.external and not fixture.errors
    finally:
        fixture.close()


class DetailFixture(Fixture):
    def __init__(self, browser, base, mode):
        self.mode = mode
        self.wallet_reads = 0
        self.state_reads = 0
        self.reads = []
        super().__init__(browser, base)

    def route(self, route):
        url = urlsplit(route.request.url)
        if url.hostname != '127.0.0.1':
            return super().route(route)
        if url.path.startswith('/api/'):
            assert route.request.method == 'GET', 'credit detail probes are read-only'
            self.reads.append(url.path+'?'+url.query)
        if url.path == '/api/state':
            self.state_reads += 1
            if self.mode in ('cold-with-wallet', 'legacy-pending') and self.state_reads <= 2:
                return answer(route, dict(accounts=[], creditPending=True))
            if self.mode in ('legacy-failure', 'all-failure') or (self.mode == 'stale-legacy' and self.state_reads > 2):
                return answer(route, dict(ok=False, error='accounts_unavailable'), 503)
            if self.mode in ('expiry', 'unknown-expiry', 'zero-expiry'):
                def entry(uid, credits):
                    return dict(account(uid, 'workbuddy'), credits=credits)
                if self.mode == 'unknown-expiry':
                    return answer(route, dict(accounts=[entry('fixture-unknown', dict(remain=100, expiring=None))], creditPending=False))
                if self.mode == 'zero-expiry':
                    return answer(route, dict(accounts=[entry('fixture-zero', dict(remain=30, expiry=expiry_buckets(unlimited=30), expiring=0))], creditPending=False))
                return answer(route, dict(accounts=[
                    entry('fixture-never', dict(remain=30, expiry=expiry_buckets(unlimited=30))),
                    entry('fixture-unknown', dict(remain=100, expiring=None)),
                    entry('fixture-soon', dict(remain=5, expiry=expiry_buckets(within_1d=5, next_end='2099-01-01T00:00:00Z'))),
                    entry('fixture-zero', dict(remain=10, expiring=0)),
                ], creditPending=False))
            row = dict(account('fixture-workbuddy', 'workbuddy'), credits=dict(remain=12, expiry=expiry_buckets(unlimited=12), expiring=0))
            return answer(route, dict(accounts=[row], creditPending=False))
        if url.path == '/api/workbench/accounts':
            self.wallet_reads += 1
            if self.mode in ('account-error', 'account-stale'):
                marker = dict(stale=True) if self.mode == 'account-stale' else dict(error_code='autoclaw_credit_unavailable')
                return answer(route, dict(accounts=[
                    dict(account('fixture-stale', 'autoclaw'), credits=dict(
                        remain=70, expiring=19, **marker)),
                    dict(account('fixture-wallet', 'autoclaw'), credits=dict(
                        remain=45, expiring=None, error_code='autoclaw_expiring_unavailable')),
                ]))
            if self.mode in ('wallet-failure', 'all-failure'):
                return answer(route, dict(ok=False, error='accounts_unavailable'), 503)
            if self.mode in ('cold-with-wallet', 'legacy-failure'):
                credit = dict(remain=45, expiry=expiry_buckets(unlimited=45), expiring=0)
                return answer(route, dict(accounts=[dict(account('fixture-wallet', 'autoclaw'), credits=credit)]))
            if self.mode in ('expiry', 'unknown-expiry', 'zero-expiry', 'legacy-pending'):
                return answer(route, dict(accounts=[]))
            if self.mode == 'readback-failure' and self.wallet_reads > 1:
                return answer(route, dict(ok=False, error='accounts_unavailable'), 503)
            if self.mode == 'late-readback' and self.wallet_reads > 1:
                self.pending.setdefault(('GET', '/api/workbench/accounts'), []).append(route)
                return
            credit = dict(pending=True, error_code='credit_pending', remain=None, expiring=None)
            if self.mode != 'always-pending' and self.wallet_reads > 1:
                credit = dict(remain=45, expiring=0)
            return answer(route, dict(accounts=[dict(account('fixture-wallet', 'autoclaw'), credits=credit)]))
        return super().route(route)


def expiry_buckets(**overrides):
    return dict(dict(within_1d=0, within_3d=0, within_7d=0, within_30d=0, later=0, unlimited=0), **overrides)


def detail_pending_readback(browser, base, output, mode='auto-pending'):
    f = DetailFixture(browser, base, mode)
    try:
        f.page.goto(base+'/#credits')
        if mode == 'legacy-pending':
            expect(f.page.locator('#credits-list')).to_contain_text('fixture-workbuddy')
            assert f.state_reads >= 4
        else:
            f.page.locator('[data-credit-realm=autoclaw]').click()
            f.page.locator('#credits-search').fill('fixture-wallet')
            f.page.locator('#credits-sort').select_option('remain')
            f.page.evaluate('window.fixtureCreditSearch = document.querySelector("#credits-search")')
            expect(f.page.locator('#credits-list')).to_contain_text('45')
            assert f.wallet_reads == 2
            assert f.page.locator('#credits-search').input_value() == 'fixture-wallet'
            assert f.page.locator('#credits-sort').input_value() == 'remain'
            assert f.page.locator('[data-credit-realm=autoclaw]').get_attribute('aria-pressed') == 'true'
            assert f.page.evaluate('window.fixtureCreditSearch === document.querySelector("#credits-search")')
            assert 'fixture-workbuddy' not in f.page.locator('#credits-list').inner_text()
        assert all('refresh=1' not in path for path in f.reads)
        if output:
            f.page.screenshot(path=str(output/(mode+'.png')), full_page=True)
    finally:
        f.close()


def detail_expiry_completeness(browser, base, output):
    f = DetailFixture(browser, base, 'expiry')
    try:
        f.page.goto(base+'/#credits')
        head = f.page.locator('#credits-head')
        expect(head).to_contain_text('≥ 5')
        expect(head).to_contain_text('1 个账号到期额未知')
        expect(head).to_contain_text('2 个账号到期时间未知')
        expect(head).not_to_contain_text('无到期积分')
        for sort in ('expiring', 'next'):
            f.page.locator('#credits-sort').select_option(sort)
            rows = f.page.locator('#credits-list tr[data-credit-row]')
            assert rows.first.get_attribute('data-credit-row') == 'fixture-unknown'
            assert '未知' in rows.first.inner_text()
        zero = f.page.locator('[data-credit-row=fixture-zero]')
        assert '7 天内到期 0' in zero.inner_text()
        assert '到期时间未知' in zero.inner_text()
        assert '无到期积分' in f.page.locator('[data-credit-row=fixture-never]').inner_text()
        f.page.locator('#credits-search').fill('fixture-zero')
        expect(head).to_contain_text('≥ 5')
        if output:
            f.page.locator('#credits-search').fill('')
            f.page.screenshot(path=str(output/'expiry-completeness.png'), full_page=True)
    finally:
        f.close()


def detail_pending_budget(browser, base):
    f = DetailFixture(browser, base, 'always-pending')
    # Accelerate only credit readback delays, preserving the real readback loop.
    f.page.add_init_script("""const original = window.setTimeout;
        window.setTimeout = (fn, ms, ...args) => original(fn, [1000,2000,4000,8000,15000,30000,60000].includes(ms) ? 30 : ms, ...args);""")
    try:
        f.page.goto(base+'/#credits')
        expect(f.page.locator('#credits-head')).to_contain_text('自动回读已结束')
        assert f.wallet_reads == 8, 'initial read plus seven bounded readbacks expected'
        f.page.wait_for_timeout(100)
        assert f.wallet_reads == 8
        expect(f.page.locator('#credits-head')).not_to_contain_text('查询中')
    finally:
        f.close()


def detail_known_and_unknown(browser, base, output, known_zero=False):
    mode = 'zero-expiry' if known_zero else 'unknown-expiry'
    f = DetailFixture(browser, base, mode)
    try:
        f.page.goto(base+'/#credits')
        metric = f.page.locator('#credits-head .metric').first
        expect(metric.locator('b')).to_have_text('0' if known_zero else '未知')
        if known_zero:
            expect(f.page.locator('#credits-head')).to_contain_text('暂无即将作废的积分')
            expect(f.page.locator('#credits-head')).to_contain_text('无到期积分')
        else:
            expect(f.page.locator('#credits-head')).not_to_contain_text('暂无即将作废的积分')
            expect(f.page.locator('#credits-head')).not_to_contain_text('无到期积分')
        if output:
            f.page.screenshot(path=str(output/(mode+'.png')), full_page=True)
    finally:
        f.close()


def detail_readback_failure(browser, base):
    f = DetailFixture(browser, base, 'readback-failure')
    try:
        f.page.goto(base+'/#credits')
        f.page.locator('[data-credit-realm=autoclaw]').click()
        f.page.locator('#credits-search').fill('fixture-wallet')
        expect(f.page.locator('#credits-head')).to_contain_text('自动回读已结束')
        expect(f.page.locator('[data-credit-row=fixture-wallet]')).to_contain_text('未知')
        expect(f.page.locator('#credits-head')).to_contain_text('1/2 个账号取到')
        assert f.page.locator('#credits-search').input_value() == 'fixture-wallet'
        assert f.page.locator('[data-credit-realm=autoclaw]').get_attribute('aria-pressed') == 'true'
        assert f.wallet_reads == 2
    finally:
        f.close()


def detail_stale_balance(browser, base):
    f = DetailFixture(browser, base, 'stale-legacy')
    try:
        f.page.goto(base+'/#credits')
        head = f.page.locator('#credits-head')
        legacy = f.page.locator('[data-credit-row=fixture-workbuddy]')
        expect(legacy).to_contain_text('12')
        expect(head).to_contain_text('自动回读已结束')
        expect(legacy).to_contain_text('上次快照 12')
        expect(f.page.locator('[data-credit-row=fixture-wallet]')).to_contain_text('45')
        expect(head.locator('.metric b').nth(1)).to_have_text('≥ 45')
        expect(head).to_contain_text('读取失败')
        f.page.locator('#credits-search').fill('fixture-workbuddy')
        f.page.locator('#credits-sort').select_option('remain')
        expect(head.locator('.metric b').nth(1)).to_have_text('≥ 45')
        expect(head).not_to_contain_text('暂无即将作废的积分')
        assert f.wallet_reads == 2 and all('refresh=1' not in path for path in f.reads)
    finally:
        f.close()


def account_refresh_failure(browser, base, mode):
    # A successful account-list request can return the last good wallet with
    # an error. A separate failure of only the expiry lookup keeps its balance.
    f = DetailFixture(browser, base, mode)
    try:
        page = f.page
        page.goto(base+'/#credits')
        head = page.locator('#credits-head')
        stale = page.locator('[data-credit-row=fixture-stale]')
        stale.wait_for()
        totals = head.locator('.metric b').all_inner_texts()
        assert totals == ['未知', '≥ 57', '未知'], f'unexpected expiry, balance, date: {totals}'
        expect(head).to_contain_text('2/3 个账号取到')
        expect(stale).to_contain_text('上次快照 70')
        expect(stale).to_contain_text('7 天内到期 未知')
        expect(page.locator('[data-credit-row=fixture-wallet]')).to_contain_text('45')
        page.locator('#credits-search').fill('fixture-stale')
        expect(head.locator('.metric b').nth(1)).to_have_text('≥ 57')
        page.locator('#navigation a[href="#accounts"]').click()
        page.locator('#account-provider [data-provider-choice=autoclaw]').click()
        summary = page.locator('#account-credit-summary')
        expect(summary).to_contain_text('1/2 个账号已读取')
        expect(summary).to_contain_text('≥ 45')
        cell = page.locator('[data-credit-account=fixture-stale]')
        expect(cell).to_contain_text('刷新失败，显示上次余额')
        expect(cell).not_to_contain_text('19 即将过期')
        assert all('refresh=1' not in path for path in f.reads)
    finally:
        f.close()


def detail_incomplete_services(browser, base, mode):
    f = DetailFixture(browser, base, mode)
    try:
        f.page.goto(base+'/#credits')
        if mode == 'all-failure':
            expect(f.page.locator('#view')).to_contain_text('读取失败')
            expect(f.page.locator('#view')).not_to_contain_text('暂无积分数据')
            return
        head = f.page.locator('#credits-head')
        uid, value = ('fixture-workbuddy', '12') if mode == 'wallet-failure' else ('fixture-wallet', '45')
        expect(f.page.locator('[data-credit-row='+uid+']')).to_contain_text(value, timeout=2000)
        text = head.inner_text()
        assert '暂无即将作废的积分' not in text and '无到期积分' not in text, 'incomplete services reported as known zero'
        assert '≥ '+value in text and '未知' in text, 'partial totals or missing date not marked'
        if mode == 'cold-with-wallet':
            assert '查询中' in text
            expect(head).to_contain_text('暂无即将作废的积分')
            expect(head).to_contain_text('无到期积分')
            expect(head.locator('.metric b').nth(1)).to_have_text('57')
        else:
            assert '读取失败' in text and ('AutoClaw' if mode == 'wallet-failure' else 'WorkBuddy') in text
        assert all('refresh=1' not in path for path in f.reads)
    finally:
        f.close()


def detail_late_readback(browser, base):
    f = DetailFixture(browser, base, 'late-readback')
    try:
        f.page.goto(base+'/#credits')
        f.wait_held('/api/workbench/accounts', timeout_ms=3000)
        f.page.locator('#navigation a[href="#tasks"]').click()
        f.page.locator('[data-plan-row=fixture-plan-checkin]').wait_for()
        try:
            f.release('/api/workbench/accounts', dict(accounts=[dict(account('fixture-wallet', 'autoclaw'), credits=dict(remain=45, expiring=0))]))
        except Exception:
            # Navigation has already aborted the superseded read on Chromium.
            pass
        expect(f.page.locator('h1')).to_have_text('任务')
        assert f.page.locator('#credits-head').count() == 0
        assert f.page.locator('[data-plan-row=fixture-plan-checkin]').is_visible()
    finally:
        f.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--output', type=Path)
    parser.add_argument('--case', action='append', default=[])
    args = parser.parse_args()
    if args.output:
        args.output.mkdir(parents=True, exist_ok=True)
    server = assets_server()
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    results = []
    try:
        with sync_playwright() as pw:
            browser = pw.chromium.launch(headless=True)
            try:
                base = f'http://127.0.0.1:{server.server_port}'
                cases = [
                    ('supplier_wallet_and_lazy_charges', lambda: exercise(browser, base)),
                    ('auto_pending_preserves_filters', lambda: detail_pending_readback(browser, base, args.output)),
                    ('legacy_pending_readback', lambda: detail_pending_readback(browser, base, args.output, 'legacy-pending')),
                    ('expiry_completeness_and_sort', lambda: detail_expiry_completeness(browser, base, args.output)),
                    ('pending_budget_stops_truthfully', lambda: detail_pending_budget(browser, base)),
                    ('unknown_expiry_is_not_zero', lambda: detail_known_and_unknown(browser, base, args.output)),
                    ('reported_zero_stays_zero', lambda: detail_known_and_unknown(browser, base, args.output, True)),
                    ('failed_readback_preserves_snapshot_and_filters', lambda: detail_readback_failure(browser, base)),
                    ('stale_balance_excluded_from_live_total', lambda: detail_stale_balance(browser, base)),
                    ('account_error_excludes_only_stale_wallet', lambda: account_refresh_failure(browser, base, 'account-error')),
                    ('stale_flag_excludes_only_stale_wallet', lambda: account_refresh_failure(browser, base, 'account-stale')),
                    *[(mode, lambda mode=mode: detail_incomplete_services(browser, base, mode))
                      for mode in ('wallet-failure', 'legacy-failure', 'all-failure', 'cold-with-wallet')],
                    ('late_credit_readback_keeps_new_route', lambda: detail_late_readback(browser, base)),
                ]
                if set(args.case) - {name for name, _ in cases}:
                    raise ValueError('unknown credit browser case')
                for name, run in cases:
                    if args.case and name not in args.case:
                        continue
                    try:
                        run()
                        results.append(dict(name=name, passed=True))
                        print('PASS '+name, flush=True)
                    except Exception as error:
                        results.append(dict(name=name, passed=False, error=str(error)[:1500]))
                        print('FAIL '+name+': '+str(error)[:160], flush=True)
            finally:
                browser.close()
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)
        if args.output:
            (args.output/'result.json').write_text(json.dumps(dict(cases=results), ensure_ascii=False, indent=2), encoding='utf-8')
    return 0 if results and all(case['passed'] for case in results) else 1


if __name__ == '__main__':
    raise SystemExit(main())
