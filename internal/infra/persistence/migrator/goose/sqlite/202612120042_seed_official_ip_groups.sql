-- +goose Up
INSERT INTO of_waf_ip_groups (name, type, builtin_key, enabled, subscription_url, subscription_format)
VALUES
    ('Cloudflare CDN', 'subscription', 'cloudflare_cdn', FALSE, 'https://api.cloudflare.com/client/v4/ips', 'json'),
    ('Cloudflare WARP ingress', 'subscription', 'cloudflare_warp', FALSE, 'https://developers.cloudflare.com/cloudflare-one/team-and-resources/devices/cloudflare-one-client/deployment/firewall/index.md', 'text'),
    ('Google common crawlers', 'subscription', 'google_common', FALSE, 'https://developers.google.com/crawling/ipranges/common-crawlers.json', 'json'),
    ('Google special crawlers', 'subscription', 'google_special', FALSE, 'https://developers.google.com/crawling/ipranges/special-crawlers.json', 'json'),
    ('Google user-triggered fetchers', 'subscription', 'google_users', FALSE, 'https://developers.google.com/crawling/ipranges/user-triggered-fetchers.json', 'json'),
    ('Google-operated user-triggered fetchers', 'subscription', 'google_fetchers', FALSE, 'https://developers.google.com/crawling/ipranges/user-triggered-fetchers-google.json', 'json'),
    ('Google user-triggered agents', 'subscription', 'google_agents', FALSE, 'https://developers.google.com/crawling/ipranges/user-triggered-agents.json', 'json'),
    ('Applebot', 'subscription', 'applebot', FALSE, 'https://search.developer.apple.com/applebot.json', 'json'),
    ('Bingbot', 'subscription', 'bingbot', FALSE, 'https://www.bing.com/toolbox/bingbot.json', 'json'),
    ('GPTBot', 'subscription', 'gptbot', FALSE, 'https://openai.com/gptbot.json', 'json'),
    ('OAI-SearchBot', 'subscription', 'oai_searchbot', FALSE, 'https://openai.com/searchbot.json', 'json'),
    ('ChatGPT-User', 'subscription', 'chatgpt_user', FALSE, 'https://openai.com/chatgpt-user.json', 'json');

-- +goose Down
DELETE FROM of_waf_ip_groups WHERE builtin_key IN (
    'cloudflare_cdn', 'cloudflare_warp', 'google_common', 'google_special',
    'google_users', 'google_fetchers', 'google_agents', 'applebot', 'bingbot',
    'gptbot', 'oai_searchbot', 'chatgpt_user'
);
