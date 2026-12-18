#!/usr/bin/env python3
"""为已灌好主数据的隔离基准库补齐其余后台板块的测试数据。

与 populate-bench.py 的分工：
- populate-bench.py 只跑一次，负责联系人 20w、投递 60w 等主数据；
- 本脚本在其之后运行，补齐邮箱质量检测、客户回复、动态分组、导入历史、
  双重确认凭据、人工对账、媒体库等板块，让后台每个可见页面都有可操作的数据。

安全约束（与 populate-bench.py 一致）：
- 只连隔离的 listmonk_bench 库，检测到 subscribers 为空会拒绝执行；
- 所有地址是合成的 *@bench.example.com，不启动任何任务、不发任何邮件；
- IMAP 凭据是随机字节，enabled=false，不会触发真实收信；
- 每个板块用「表非空则跳过」实现幂等，重复运行不会重复插数据；
- 需要重灌某板块时用 --reset 显式清空该板块（仅这些定制表）。

用法：
    python3 scripts/populate-bench-extra.py
    python3 scripts/populate-bench-extra.py --seed 2026 --reset
"""

import argparse
import hashlib
import json
import random
import uuid
from datetime import datetime, timedelta, timezone

import psycopg

DEFAULT_DB = "postgresql://listmonk_bench:listmonk_bench@localhost:5432/listmonk_bench"

# 各板块目标数量（按后台可见页面规模设定，避免无意义的百万级冗余）
NUM_QUALITY_JOBS = 10          # 最近 10 次检测任务
QUALITY_PER_JOB = 5000         # 每个任务每档 5000 人，4 档共 2w 人
QUALITY_POOL = 30000           # 从最近 3w 联系人中抽取，保证后台首页可见检测结果
NUM_REPLY_MAILBOXES = 5        # 收件邮箱（含 admin 默认邮箱）
NUM_REPLY_ATTEMPTS = 8000      # 发送尝试
NUM_REPLIES = 6000             # 匹配到的回复（human/auto 混合）
NUM_SEGMENTS = 40              # 动态分组
NUM_IMPORTS = 60               # 导入历史
NUM_EVIDENCE = 12000           # 双重确认凭据
NUM_ACTIONS = 6000             # 人工对账 / 重试快照
NUM_MEDIA = 120                # 媒体库

ADMIN_USER = "admin"

# 质量结果的合法取值，取自 cmd/quality.go 与 internal/emailquality
QUALITY_STATES = ["safe", "risky", "invalid", "unknown"]
DNS_STATES = ["mx", "implicit_mx", "null_mx", "invalid", "reserved", "mx_unresolved", "unknown", "skipped"]
REASONS = ["invalid_syntax", "invalid_domain", "reserved_domain", "null_mx", "implicit_mx",
           "dns_unknown", "mx_unresolved", "role", "disposable", "typo", "bad_mailbox",
           "hard_bounce", "soft_bounce", "accepted", "confirmed", "unconfirmed"]
SUGGESTIONS = ["gmail.com", "hotmail.com", "outlook.com", "yahoo.com", "qq.com", "163.com", "126.com"]
IMPORT_FORMATS = ["xlsx", "xlsx", "csv", "zip"]
IMPORT_STATUSES = ["finished", "finished", "finished", "failed", "stopped", "processing"]
SEGMENT_FILTER_KEYS = ["list_id", "status", "subscription_status", "tag", "search"]


def sha256hex(s):
    return hashlib.sha256(s.encode("utf-8")).hexdigest()


def pgarray(items):
    if not items:
        return "{}"
    return "{" + ",".join('"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"' for s in items) + "}"


def rand_time(now, days):
    return now - timedelta(seconds=random.randint(0, days * 86400))


def copy_rows(cur, table, columns, rows):
    with cur.copy("COPY {} ({}) FROM STDIN".format(table, ",".join(columns))) as cp:
        for row in rows:
            cp.write_row(row)


def count(cur, table):
    cur.execute("SELECT count(*) FROM {}".format(table))
    return cur.fetchone()[0]


def jsonb(value):
    """COPY 写入 JSONB 列时的文本表示。"""
    return json.dumps(value, ensure_ascii=False)


def main():
    p = argparse.ArgumentParser(description="补齐隔离基准库其余后台板块的测试数据。")
    p.add_argument("--db", default=DEFAULT_DB, help="PostgreSQL DSN")
    p.add_argument("--seed", type=int, default=2026, help="随机种子（可复现）")
    p.add_argument("--reset", action="store_true", help="先清空本脚本负责的板块表（不碰主数据）")
    args = p.parse_args()

    random.seed(args.seed)
    now = datetime.now(timezone.utc)
    db = psycopg.connect(args.db, autocommit=True)
    cur = db.cursor()

    # 保护：必须在已灌好主数据的库上运行。
    if count(cur, "subscribers") == 0:
        raise SystemExit("REFUSING: subscribers 为空。请先运行 populate-bench.py 灌入主数据。")

    # 本脚本负责的表。--reset 只清这些，且顺序满足外键。
    owned = ["campaign_replies", "reply_attempts", "reply_imap_settings", "user_reply_mailboxes",
             "email_quality_items", "email_quality_jobs", "subscriber_email_evidence",
             "subscriber_imports", "subscriber_segments", "campaign_delivery_actions",
             "campaign_media", "media"]
    if args.reset:
        print("--reset: 清空本脚本负责的板块表")
        for t in owned:
            cur.execute("TRUNCATE TABLE {} CASCADE".format(t))

    def skip(table, target):
        """表非空则跳过，保证幂等；返回是否应跳过。"""
        n = count(cur, table)
        if n >= target:
            print(f"SKIP {table}: 已有 {n} 行")
            return True
        if n > 0:
            raise SystemExit(f"REFUSING: {table} 有 {n} 行但不完整（目标 {target}）。"
                             f"如要重灌请加 --reset。")
        return False

    # 用户 / 列表 / 投递 / 联系人 ID 与邮箱（整个脚本共享）
    cur.execute("SELECT id, username FROM users ORDER BY id")
    users = cur.fetchall()
    user_ids = [u[0] for u in users]
    cur.execute("SELECT id FROM users WHERE username=%s", [ADMIN_USER])
    admin_id = cur.fetchone()[0]
    cur.execute("SELECT id FROM lists WHERE status='active' ORDER BY id")
    active_list_ids = [r[0] for r in cur.fetchall()]
    cur.execute("SELECT id, email FROM subscribers ORDER BY id")
    sub_rows = cur.fetchall()
    sub_ids = [r[0] for r in sub_rows]
    sub_email = {r[0]: r[1] for r in sub_rows}
    cur.execute("SELECT id FROM campaigns WHERE status='finished' ORDER BY id")
    camp_ids = [r[0] for r in cur.fetchall()]
    cur.execute("SELECT id FROM templates ORDER BY id LIMIT 1")
    template_id = cur.fetchone()[0]
    print(f"引用数据: {len(users)} 用户 / {len(active_list_ids)} 列表 / "
          f"{len(sub_ids)} 联系人 / {len(camp_ids)} 任务")

    # -------------------------------------------------- 1. 导入历史 --
    # 先建导入记录，邮箱质量检测任务通过 import_id 关联，模拟「Excel 导入后检测」。
    if not skip("subscriber_imports", NUM_IMPORTS):
        def gen_imports():
            for i in range(NUM_IMPORTS):
                total = random.randint(200, 20000)
                status = random.choice(IMPORT_STATUSES)
                imported = total if status == "finished" else random.randint(0, total // 2)
                invalid = random.randint(0, max(1, total // 20))
                duplicates = random.randint(0, imported // 10)
                existing = random.randint(0, imported // 5)
                fmt = random.choice(IMPORT_FORMATS)
                uid = random.choice(user_ids)
                t = rand_time(now, 120)
                yield (uid, f"bench_contacts_{2026}{random.randint(1,12):02d}{random.randint(1,28):02d}_{i:03d}.{fmt}",
                       fmt, status, total, imported, invalid, duplicates, existing, t, t)

        copy_rows(cur, "subscriber_imports",
                  ["user_id", "filename", "format", "status", "total", "imported",
                   "invalid", "duplicates", "existing", "created_at", "updated_at"], gen_imports())
        print(f"{count(cur, 'subscriber_imports')} subscriber imports")

    cur.execute("SELECT id FROM subscriber_imports ORDER BY id")
    import_ids = [r[0] for r in cur.fetchall()]

    # --------------------------------------- 2. 邮箱质量检测任务与明细 --
    if not skip("email_quality_items", QUALITY_PER_JOB * len(QUALITY_STATES)):
        # 每个任务覆盖每个等级各 QUALITY_PER_JOB 人，最新任务的明细更密集，
        # 保证后台「质量等级/邮箱类型/检测依据/上次检测」四列都有可筛选的值。
        job_specs = []  # (job_id, 是否完成)
        for j in range(NUM_QUALITY_JOBS):
            finished = j < NUM_QUALITY_JOBS - 1  # 最后一个任务排队中，用于演示 pending
            cur.execute("""
                INSERT INTO email_quality_jobs (user_id, import_id, scope, total, created_at, finished_at)
                VALUES (%s, %s, %s, %s, %s, %s) RETURNING id
            """, [random.choice(user_ids), random.choice(import_ids) if import_ids else None,
                  random.choice(["manual", "excel"]),
                  QUALITY_PER_JOB * len(QUALITY_STATES) if finished else 0,
                  now - timedelta(days=NUM_QUALITY_JOBS - j),
                  now - timedelta(days=NUM_QUALITY_JOBS - j - 1) if finished else None])
            job_specs.append((cur.fetchone()[0], finished))
        print(f"{count(cur, 'email_quality_jobs')} email quality jobs")

        # 后台质量页默认按 subscriber id 倒序展示，所以只从最近 QUALITY_POOL
        # 个联系人里抽样，确保第一页就能看到各等级结果，而不是一片「未检测」。
        recent_pool = sub_ids[-QUALITY_POOL:]

        def make_result(state):
            """构造 internal/emailquality.Result 同构的 JSONB，取值全部在白名单内。"""
            role = disposable = free = False
            suggestion = ""
            if state == "safe":
                dns = "mx"
                reasons = ["accepted", "confirmed"] if random.random() < 0.5 else ["confirmed"]
                free = random.random() < 0.4
            elif state == "risky":
                kind = random.choice(["role", "disposable", "typo", "hard_bounce", "soft_bounce", "implicit_mx"])
                reasons = [kind]
                if kind == "role":
                    role = True
                elif kind == "disposable":
                    disposable = True
                elif kind == "typo":
                    suggestion = random.choice(SUGGESTIONS)
                elif kind != "implicit_mx":
                    reasons.append("unconfirmed")
                else:
                    dns = "implicit_mx"
                dns = "implicit_mx" if kind == "implicit_mx" else "mx"
            elif state == "invalid":
                dns = random.choice(["null_mx", "invalid", "skipped", "mx"])
                reasons = ["null_mx" if dns == "null_mx" else
                           "invalid_domain" if dns == "invalid" else
                           "invalid_syntax" if dns == "skipped" else "bad_mailbox"]
            else:  # unknown
                dns = random.choice(["mx_unresolved", "unknown", "mx"])
                reasons = ["mx_unresolved" if dns == "mx_unresolved" else
                           "dns_unknown" if dns == "unknown" else "unconfirmed"]
            if state != "invalid":
                reasons.append("unconfirmed" if "confirmed" not in reasons else "confirmed")
            return {"quality": state, "reasons": list(dict.fromkeys(reasons)), "role": role,
                    "free": free, "disposable": disposable, "suggestion": suggestion, "dns": dns}

        def gen_items():
            for job_id, finished in job_specs:
                if not finished:
                    continue
                # 同一次任务内先抽样再按等级切片，保证 (job_id, subscriber_id) 不重复。
                batch = random.sample(recent_pool, QUALITY_PER_JOB * len(QUALITY_STATES))
                for idx, state in enumerate(QUALITY_STATES):
                    for sid in batch[idx * QUALITY_PER_JOB:(idx + 1) * QUALITY_PER_JOB]:
                        email = sub_email[sid]
                        checked = rand_time(now, 60)
                        # unknown 1 小时过期，其余 7 天；少量过期演示「已过期」。
                        ttl = timedelta(hours=1) if state == "unknown" else timedelta(days=7)
                        if random.random() < 0.03:
                            expires = checked + timedelta(seconds=1)
                        else:
                            expires = max(now, checked) + ttl
                        yield (job_id, sid, sha256hex(email), jsonb(make_result(state)), checked, expires)

        copy_rows(cur, "email_quality_items",
                  ["job_id", "subscriber_id", "email_hash", "result", "checked_at", "expires_at"], gen_items())
        print(f"{count(cur, 'email_quality_items')} email quality items")

    # -------------------------------------- 3. 双重确认凭据（邮箱证据） --
    if not skip("subscriber_email_evidence", NUM_EVIDENCE):
        def gen_evidence():
            for sid in random.sample(sub_ids, NUM_EVIDENCE):
                yield (sid, sha256hex(sub_email[sid]), rand_time(now, 180))

        copy_rows(cur, "subscriber_email_evidence",
                  ["subscriber_id", "email_hash", "confirmed_at"], gen_evidence())
        print(f"{count(cur, 'subscriber_email_evidence')} email evidence")

    # ------------------------------------------------- 4. 动态分组 --
    if not skip("subscriber_segments", NUM_SEGMENTS):
        def gen_segments():
            names = set()
            for i in range(NUM_SEGMENTS):
                uid = random.choice(user_ids)
                key = random.choice(SEGMENT_FILTER_KEYS)
                if key == "list_id":
                    filt = {"list_id": [str(random.choice(active_list_ids))],
                            "subscription_status": ["confirmed"]}
                elif key == "status":
                    filt = {"status": [random.choice(["enabled", "disabled", "blocklisted"])]}
                elif key == "subscription_status":
                    filt = {"list_id": [str(random.choice(active_list_ids))],
                            "subscription_status": [random.choice(["confirmed", "unconfirmed", "unsubscribed"])]}
                elif key == "tag":
                    filt = {"tag": [random.choice(["mango", "harbour", "lantern", "meadow"])]}
                else:
                    filt = {"search": [sub_email[random.choice(sub_ids)]]}
                name = f"Bench Segment {i} ({key})"
                if name in names:
                    continue
                names.add(name)
                t = rand_time(now, 90)
                yield (uid, name, jsonb(filt), t, t)

        copy_rows(cur, "subscriber_segments",
                  ["user_id", "name", "filters", "created_at", "updated_at"], gen_segments())
        print(f"{count(cur, 'subscriber_segments')} segments")

    # -------------------------------------------- 5. 收件邮箱与回复链路 --
    if not skip("user_reply_mailboxes", NUM_REPLY_MAILBOXES):
        # admin 默认邮箱排第一，登录 admin 即可看到完整回复报表。
        cur.execute("""
            INSERT INTO user_reply_mailboxes (user_id, email, is_default)
            VALUES (%s, %s, TRUE)
        """, [admin_id, f"admin.reply@bench.example.com"])
        for i in range(NUM_REPLY_MAILBOXES - 1):
            uid = random.choice(user_ids)
            cur.execute("""
                INSERT INTO user_reply_mailboxes (user_id, email, is_default)
                VALUES (%s, %s, FALSE)
            """, [uid, f"bench.reply{i}@bench.example.com"])
        print(f"{count(cur, 'user_reply_mailboxes')} reply mailboxes")

        cur.execute("SELECT id FROM user_reply_mailboxes ORDER BY id")
        mailbox_ids = [r[0] for r in cur.fetchall()]
        # IMAP 默认关闭，secret 为随机字节，不会触发真实收信。
        def gen_imap():
            for mid in mailbox_ids:
                yield (mid, "imap.bench.example.com", bytes(random.randbytes(32)),
                       False, 1, random.randint(1, 10000), rand_time(now, 7), "",
                       now, random.randint(1, 10**9))

        copy_rows(cur, "reply_imap_settings",
                  ["mailbox_id", "host", "secret", "enabled", "uidvalidity", "last_uid",
                   "last_sync", "last_error", "next_sync", "revision"], gen_imap())
        print(f"{count(cur, 'reply_imap_settings')} imap settings")

        # reply_attempts 必须引用 (campaign_id, subscriber_id) 的投递外键，
        # 其中与 accepted 投递 message_id 一致的部分才计入回复率分母。
        cur.execute("""
            SELECT campaign_id, subscriber_id, message_id, accepted_at
            FROM campaign_deliveries
            WHERE status='accepted' AND message_id <> ''
            ORDER BY random() LIMIT %s
        """, [NUM_REPLY_ATTEMPTS])
        accepted = cur.fetchall()
        # 每个 (campaign, subscriber) 一条 attempt，message_id 全局唯一。
        def gen_attempts():
            for ci, sid, msgid, acc in accepted:
                mid = random.choice(mailbox_ids)
                yield (msgid, mid, ci, sid, sha256hex(sub_email[sid]),
                       1, acc or rand_time(now, 90))

        copy_rows(cur, "reply_attempts",
                  ["message_id", "mailbox_id", "campaign_id", "subscriber_id", "recipient_hash",
                   "attempt", "sent_at"], gen_attempts())
        print(f"{count(cur, 'reply_attempts')} reply attempts")

        cur.execute("SELECT message_id, mailbox_id FROM reply_attempts ORDER BY message_id")
        attempts = cur.fetchall()
        def gen_replies():
            for j, (msgid, mid) in enumerate(random.sample(attempts, min(NUM_REPLIES, len(attempts)))):
                kind = "human" if random.random() < 0.7 else "auto"
                yield (mid, msgid, sha256hex(f"reply-{msgid}-{j}")[:32], 1, j % 50000 + 1,
                       kind, f"Re: Benchmark Campaign {random.randint(1, 200)}",
                       rand_time(now, 60), rand_time(now, 60))

        copy_rows(cur, "campaign_replies",
                  ["mailbox_id", "original_id", "reply_hash", "uidvalidity", "uid",
                   "kind", "subject", "received_at", "created_at"], gen_replies())
        print(f"{count(cur, 'campaign_replies')} replies")
    else:
        print("SKIP reply chain: user_reply_mailboxes 非空")

    # --------------------------------------- 6. 人工对账 / 重试快照 --
    if not skip("campaign_delivery_actions", NUM_ACTIONS):
        cur.execute("""
            SELECT campaign_id, subscriber_id, status, message_id, error_message, smtp_code,
                   attempt_count, updated_at
            FROM campaign_deliveries WHERE status IN ('failed','accepted','unknown')
            ORDER BY random() LIMIT %s
        """, [NUM_ACTIONS])
        rows = cur.fetchall()
        actions = ["retry", "mark_accepted", "mark_failed"]
        def gen_actions():
            for ci, sid, st, msgid, err, code, attempts, upd in rows:
                yield (ci, sid, random.choice(actions), random.choice(user_ids),
                       "基准测试合成的人工对账记录", st, msgid or "", err or "", code,
                       attempts, upd, rand_time(now, 30))

        copy_rows(cur, "campaign_delivery_actions",
                  ["campaign_id", "subscriber_id", "action", "actor_id", "note",
                   "previous_status", "previous_message_id", "previous_error", "previous_smtp_code",
                   "previous_attempt_count", "previous_updated_at", "created_at"], gen_actions())
        print(f"{count(cur, 'campaign_delivery_actions')} delivery actions")

    # ---------------------------------------------------- 7. 媒体库 --
    if not skip("media", NUM_MEDIA):
        def gen_media():
            for i in range(NUM_MEDIA):
                yield (str(uuid.uuid4()), "filesystem", f"bench-image-{i:04d}.jpg", "image/jpeg",
                       f"bench-image-{i:04d}-thumb.jpg", pgarray(random.sample(["bench", "demo", "banner"], 2)),
                       jsonb({"width": 1200, "height": 800}), rand_time(now, 180))

        copy_rows(cur, "media",
                  ["uuid", "provider", "filename", "content_type", "thumb", "tags", "meta", "created_at"],
                  gen_media())
        print(f"{count(cur, 'media')} media")

        cur.execute("SELECT id FROM media ORDER BY id")
        media_ids = [r[0] for r in cur.fetchall()]
        def gen_campaign_media():
            seen = set()
            for _ in range(NUM_MEDIA * 2):
                ci = random.choice(camp_ids)
                mid = random.choice(media_ids)
                if (ci, mid) in seen:
                    continue
                seen.add((ci, mid))
                yield (ci, mid, f"bench-image-{mid:04d}.jpg")

        copy_rows(cur, "campaign_media", ["campaign_id", "media_id", "filename"], gen_campaign_media())
        print(f"{count(cur, 'campaign_media')} campaign media")

    # ---------------------------------- 8. 刷新物化视图（统计 / 概览） --
    for mv in ("mat_dashboard_counts", "mat_dashboard_charts",
               "mat_list_subscriber_stats", "mat_list_charts"):
        cur.execute("REFRESH MATERIALIZED VIEW {}".format(mv))
    print("materialized views refreshed")

    db.close()
    print("DONE")


if __name__ == "__main__":
    main()
