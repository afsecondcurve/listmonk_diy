#!/usr/bin/env python3
"""Generate large-scale synthetic benchmark data for a FRESH listmonk database.

This script is intended ONLY for an isolated, empty benchmark database. It
never sends mail: every address is a synthetic *@bench.example.com address and
no campaign is started. Do not point --db at a production/business database.

All rows are streamed into PostgreSQL via COPY so that multi-million-row
imports do not accumulate in Python memory.
"""

import argparse
import json
import os
import random
import uuid
from datetime import datetime, timedelta, timezone

import psycopg

# ---------------------------------------------------------------- defaults --
DEFAULT_DB = "postgresql://listmonk_bench:listmonk_bench@localhost:5432/listmonk_bench"

NUM_SUBSCRIBERS = 200_000     # 邮件客户(联系人): 20 万
NUM_DELIVERIES = 600_000      # 发送记录: 60 万
NUM_LISTS = 50
NUM_CAMPAIGNS = 200
NUM_LINKS = 100
NUM_CLICKS = 200_000
NUM_VIEWS = 200_000
NUM_BOUNCES = 5_000
NUM_USERS = 20
NUM_ROLES = 5

MAX_SUBSCRIPTIONS = 5         # 每个联系人最多订阅的列表数
MAX_CAMPAIGN_LISTS = 5
MAX_TAGS = 3
ACTIVITY_DAYS = 90
ADMIN_USER = "admin"
ADMIN_PASSWORD = "listmonk"   # 仅用于隔离基准库的合成管理员

VERBS = ["run", "jump", "build", "wander", "gather", "carve", "float", "sketch",
         "brew", "forge", "drift", "climb", "polish", "whistle", "scatter", "mend",
         "trace", "kindle", "ramble", "harvest"]
NOUNS = ["mango", "harbour", "lantern", "meadow", "compass", "river", "thunder",
         "orchard", "pebble", "canyon", "willow", "beacon", "anchor", "sparrow",
         "cobble", "marble", "prairie", "juniper", "cinder", "quarry"]
WORDS = VERBS + NOUNS

CAMPAIGN_STATUSES = ["finished", "finished", "finished", "cancelled", "draft"]
SUBSCRIBER_STATUSES = [("enabled", 85), ("disabled", 8), ("blocklisted", 7)]
DELIVERY_STATUSES = [("accepted", 80), ("failed", 8), ("unknown", 5),
                     ("skipped", 4), ("pending", 2), ("processing", 1)]


# ----------------------------------------------------------------- helpers --
def sentence_name(n):
    words = random.sample(WORDS, n)
    return " ".join([words[0].capitalize()] + words[1:])


def camel_name():
    return "".join(w.capitalize() for w in random.sample(WORDS, 2))


def rand_tags(max_tags):
    return random.sample(WORDS, random.randint(0, max_tags))


def weighted(values):
    opts, weights = zip(*values)
    return random.choices(opts, weights=weights)[0]


def rand_time(now):
    return now - timedelta(seconds=random.randint(0, ACTIVITY_DAYS * 86400))


def pgarray(items):
    """Render a Python string list as a PostgreSQL TEXT[] literal for COPY."""
    if not items:
        return "{}"
    esc = []
    for s in items:
        esc.append('"' + s.replace('\\', '\\\\').replace('"', '\\"') + '"')
    return "{" + ",".join(esc) + "}"


def all_perms():
    f = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "permissions.json")
    with open(f) as fp:
        return [p for group in json.load(fp) for p in group["permissions"]]


def copy_rows(cur, table, columns, rows):
    """Stream ``rows`` (an iterable of tuples) into ``table`` with COPY."""
    with cur.copy("COPY {} ({}) FROM STDIN".format(table, ",".join(columns))) as cp:
        for row in rows:
            cp.write_row(row)


def count(cur, table):
    cur.execute("SELECT COUNT(*) FROM {}".format(table))
    return cur.fetchone()[0]


# ------------------------------------------------------------------- main ---
def main():
    p = argparse.ArgumentParser(description="Populate a FRESH listmonk DB with benchmark data.")
    p.add_argument("--db", default=DEFAULT_DB, help="PostgreSQL DSN")
    p.add_argument("--subscribers", type=int, default=NUM_SUBSCRIBERS)
    p.add_argument("--deliveries", type=int, default=NUM_DELIVERIES)
    p.add_argument("--lists", type=int, default=NUM_LISTS)
    p.add_argument("--campaigns", type=int, default=NUM_CAMPAIGNS)
    p.add_argument("--links", type=int, default=NUM_LINKS)
    p.add_argument("--clicks", type=int, default=NUM_CLICKS)
    p.add_argument("--views", type=int, default=NUM_VIEWS)
    p.add_argument("--bounces", type=int, default=NUM_BOUNCES)
    p.add_argument("--users", type=int, default=NUM_USERS)
    p.add_argument("--roles", type=int, default=NUM_ROLES)
    p.add_argument("--seed", type=int, default=None, help="Random seed for reproducibility")
    p.add_argument("--skip-refresh", action="store_true", help="Skip materialized view refresh")
    args = p.parse_args()

    if args.seed is not None:
        random.seed(args.seed)

    if args.deliveries > args.campaigns * args.subscribers:
        p.error("--deliveries cannot exceed campaigns * subscribers")

    now = datetime.now(timezone.utc)
    db = psycopg.connect(args.db, autocommit=True)

    # Guard: never append into a database that already has subscribers.
    with db.cursor() as cur:
        if count(cur, "subscribers") > 0:
            raise SystemExit(
                "REFUSING to run: subscribers table is not empty. "
                "This script only targets a fresh, isolated benchmark database."
            )

    with db.cursor() as cur:
        # Ensure SMTP is disabled so nothing can ever be sent by accident.
        smtp = [{"name": "disabled", "enabled": False, "host": "localhost", "port": 1025,
                 "auth_protocol": "none", "username": "", "password": "",
                 "hello_hostname": "", "max_conns": 10, "idle_timeout": "15s",
                 "wait_timeout": "5s", "max_msg_retries": 2, "msg_retry_delay": "10ms",
                 "tls_type": "none", "tls_skip_verify": False, "email_headers": [],
                 "from_addresses": [], "uuid": str(uuid.uuid4())}]
        cur.execute("UPDATE settings SET value=%s WHERE key='smtp'", [json.dumps(smtp)])
        print("smtp -> disabled (no mail will be sent)")

        # ---------------------------------------------------------- lists --
        def gen_lists():
            for _ in range(args.lists):
                yield (str(uuid.uuid4()), sentence_name(3),
                       random.choice(["public", "private"]),
                       random.choice(["single", "double"]),
                       pgarray(rand_tags(2)))

        copy_rows(cur, "lists",
                  ["uuid", "name", "type", "optin", "tags"], gen_lists())
        cur.execute("SELECT id, optin FROM lists ORDER BY id")
        list_info = cur.fetchall()
        print(f"{len(list_info)} lists")

        # ----------------------------------------------------- subscribers --
        def gen_subscribers():
            for i in range(args.subscribers):
                t = rand_time(now)
                yield (str(uuid.uuid4()), f"bench.user{i}@bench.example.com",
                       f"User {i}", "{}", weighted(SUBSCRIBER_STATUSES), t, t)

        copy_rows(cur, "subscribers",
                  ["uuid", "email", "name", "attribs", "status", "created_at", "updated_at"],
                  gen_subscribers())
        cur.execute("SELECT id FROM subscribers ORDER BY id")
        sub_ids = [r[0] for r in cur.fetchall()]
        print(f"{len(sub_ids)} subscribers")

        # --------------------------------------------------- subscriptions --
        def gen_subscriptions():
            for sid in sub_ids:
                for lid, optin in random.sample(list_info, random.randint(1, MAX_SUBSCRIPTIONS)):
                    status = ("unconfirmed" if optin == "double" else
                              random.choice(["unconfirmed", "unconfirmed", "confirmed"]))
                    t = rand_time(now)
                    yield (sid, lid, "{}", status, t, t)

        copy_rows(cur, "subscriber_lists",
                  ["subscriber_id", "list_id", "meta", "status", "created_at", "updated_at"],
                  gen_subscriptions())
        print(f"{count(cur, 'subscriber_lists')} subscriptions")

        # ---------------------------------------------------- tags (subset) --
        tag_vocab = WORDS[:20]

        def gen_tags():
            seen = set()
            # ~25% of subscribers get 1-2 tags.
            for sid in random.sample(sub_ids, k=len(sub_ids) // 4):
                for tag in random.sample(tag_vocab, random.randint(1, 2)):
                    key = (sid, tag)
                    if key not in seen:
                        seen.add(key)
                        yield (sid, tag, rand_time(now))

        copy_rows(cur, "subscriber_tags",
                  ["subscriber_id", "tag", "created_at"], gen_tags())
        print(f"{count(cur, 'subscriber_tags')} subscriber tags")

        # ------------------------------------------------------- roles --
        perms = all_perms()
        # ID 1 is the primordial super admin role with all permissions.
        cur.execute("INSERT INTO roles (id, name, type, permissions) VALUES (1, 'Super Admin', 'user', %s)",
                    [perms])
        cur.execute("SELECT SETVAL('roles_id_seq', GREATEST(1, (SELECT MAX(id) FROM roles)))")

        def gen_user_roles():
            for i in range(args.roles):
                yield (f"Role {i}", "user", random.sample(perms, random.randint(2, len(perms))))

        copy_rows(cur, "roles", ["name", "type", "permissions"], gen_user_roles())

        def gen_list_roles():
            for i in range(args.roles):
                yield (f"List Role {i}", "list", "{}")

        copy_rows(cur, "roles", ["name", "type", "permissions"], gen_list_roles())
        cur.execute("SELECT id, type FROM roles WHERE type='list' ORDER BY id DESC LIMIT %s",
                    [args.roles])
        list_role_ids = [r[0] for r in cur.fetchall()]
        cur.execute("SELECT id FROM roles WHERE type='user' AND name != 'Super Admin' ORDER BY id")
        user_role_ids = [r[0] for r in cur.fetchall()]

        def gen_role_lists():
            for rid in list_role_ids:
                for lid, _ in random.sample(list_info, random.randint(1, 5)):
                    yield (rid, lid, "list", pgarray(random.sample(["list:get", "list:manage"], 1)))

        copy_rows(cur, "roles",
                  ["parent_id", "list_id", "type", "permissions"], gen_role_lists())
        print(f"{count(cur, 'roles')} roles")

        # ------------------------------------------------------- users --
        cur.execute("""
            INSERT INTO users (id, username, password_login, password, email, name, type,
                user_role_id, list_role_id, status)
            VALUES (1, %s, TRUE, CRYPT(%s, GEN_SALT('bf')), %s, %s, 'user', 1, NULL, 'enabled')
        """, [ADMIN_USER, ADMIN_PASSWORD, f"{ADMIN_USER}@bench.example.com", "Benchmark Admin"])
        cur.execute("SELECT SETVAL('users_id_seq', 1)")

        def gen_users():
            for i in range(args.users):
                u = f"benchuser{i}"
                yield (u, ADMIN_PASSWORD, f"{u}@bench.example.com", camel_name(),
                       random.choice(user_role_ids), random.choice(list_role_ids), "enabled")

        cur.executemany("""
            INSERT INTO users (username, password_login, password, email, name, type,
                user_role_id, list_role_id, status)
            VALUES (%s, TRUE, CRYPT(%s, GEN_SALT('bf')), %s, %s, 'user', %s, %s, %s)
        """, gen_users())
        print(f"{count(cur, 'users')} users ('{ADMIN_USER}' / '{ADMIN_PASSWORD}')")

        # --------------------------------------------------- templates --
        cur.execute("""
            INSERT INTO templates (name, type, subject, body, is_default)
            VALUES ('Benchmark Template', 'campaign', 'Hello {{ .Subscriber.Name }}',
                    '<p>Hello {{ .Subscriber.Name }}</p>', true)
        """)
        cur.execute("SELECT id FROM templates ORDER BY id LIMIT 1")
        template_id = cur.fetchone()[0]

        # --------------------------------------------------- campaigns --
        def gen_campaigns():
            for i in range(args.campaigns):
                status = random.choice(CAMPAIGN_STATUSES)
                name = f"Benchmark Campaign {i}: {sentence_name(3)}"
                started = rand_time(now) if status in ("finished", "cancelled") else None
                yield (str(uuid.uuid4()), name, name, "noreply@bench.example.com",
                       "<p>" + sentence_name(8) + "</p>", "richtext", status,
                       started, "email", template_id, pgarray(rand_tags(2)))

        copy_rows(cur, "campaigns",
                  ["uuid", "name", "subject", "from_email", "body", "content_type",
                   "status", "started_at", "messenger", "template_id", "tags"],
                  gen_campaigns())
        cur.execute("SELECT id FROM campaigns ORDER BY id")
        camp_ids = [r[0] for r in cur.fetchall()]
        print(f"{len(camp_ids)} campaigns")

        def gen_campaign_lists():
            for cid in camp_ids:
                for lid, _ in random.sample(list_info, random.randint(1, MAX_CAMPAIGN_LISTS)):
                    yield (cid, lid, f"list-{lid}")

        copy_rows(cur, "campaign_lists",
                  ["campaign_id", "list_id", "list_name"], gen_campaign_lists())

        # ------------------------------------------------- deliveries --
        per_campaign = args.deliveries // len(camp_ids)
        remainder = args.deliveries - per_campaign * len(camp_ids)

        def gen_deliveries():
            for ci, cid in enumerate(camp_ids):
                k = per_campaign + (1 if ci < remainder else 0)
                # random.sample guarantees unique subscriber_id within one campaign,
                # satisfying the (campaign_id, subscriber_id) primary key.
                for sid in random.sample(sub_ids, k):
                    status = weighted(DELIVERY_STATUSES)
                    t = rand_time(now)
                    claimed = t if status in ("accepted", "failed", "unknown", "processing") else None
                    accepted = t if status == "accepted" else None
                    msgid = f"<{uuid.uuid4()}@bench.example.com>" if status == "accepted" else ""
                    code = 250 if status == "accepted" else (550 if status == "failed" else None)
                    err = "simulated failure" if status == "failed" else ""
                    yield (cid, sid, status, random.randint(0, 3), "email", msgid,
                           code, err, claimed, accepted, "", t, t)

        copy_rows(cur, "campaign_deliveries",
                  ["campaign_id", "subscriber_id", "status", "attempt_count", "messenger",
                   "message_id", "smtp_code", "error_message", "claimed_at", "accepted_at",
                   "retry_email_hash", "created_at", "updated_at"],
                  gen_deliveries())
        print(f"{count(cur, 'campaign_deliveries')} campaign deliveries")

        # ------------------------------------------------------- links --
        def gen_links():
            for i in range(args.links):
                yield (str(uuid.uuid4()), f"https://bench.example.com/{sentence_name(2).lower().replace(' ', '-')}-{i}")

        copy_rows(cur, "links", ["uuid", "url"], gen_links())
        cur.execute("SELECT id FROM links ORDER BY id")
        link_ids = [r[0] for r in cur.fetchall()]

        def gen_clicks():
            for _ in range(args.clicks):
                yield (random.choice(camp_ids), random.choice(link_ids),
                       random.choice(sub_ids), rand_time(now))

        copy_rows(cur, "link_clicks",
                  ["campaign_id", "link_id", "subscriber_id", "created_at"], gen_clicks())
        print(f"{count(cur, 'link_clicks')} link clicks")

        def gen_views():
            for _ in range(args.views):
                yield (random.choice(camp_ids), random.choice(sub_ids), rand_time(now))

        copy_rows(cur, "campaign_views",
                  ["campaign_id", "subscriber_id", "created_at"], gen_views())
        print(f"{count(cur, 'campaign_views')} campaign views")

        def gen_bounces():
            for _ in range(args.bounces):
                yield (random.choice(sub_ids), random.choice(camp_ids),
                       random.choice(["soft", "hard", "complaint"]), "bench", rand_time(now))

        copy_rows(cur, "bounces",
                  ["subscriber_id", "campaign_id", "type", "source", "created_at"], gen_bounces())
        print(f"{count(cur, 'bounces')} bounces")

        # --------------------------------- realistic campaign counters --
        cur.execute("""
            UPDATE campaigns c SET
                sent = stats.sent,
                to_send = stats.sent,
                max_subscriber_id = (SELECT MAX(id) FROM subscribers),
                last_subscriber_id = (SELECT MAX(id) FROM subscribers),
                delivery_initialized = TRUE,
                started_at = COALESCE(started_at, NOW() - INTERVAL '30 days')
            FROM (
                SELECT campaign_id, COUNT(*) FILTER (WHERE status IN ('accepted','unknown')) AS sent
                FROM campaign_deliveries GROUP BY campaign_id
            ) stats
            WHERE c.id = stats.campaign_id AND c.status = 'finished'
        """)
        print("campaign counters updated")

        if not args.skip_refresh:
            for mv in ("mat_dashboard_counts", "mat_dashboard_charts",
                       "mat_list_subscriber_stats", "mat_list_charts"):
                cur.execute("REFRESH MATERIALIZED VIEW {}".format(mv))
            print("materialized views refreshed")

    db.close()
    print("DONE")


if __name__ == "__main__":
    main()
