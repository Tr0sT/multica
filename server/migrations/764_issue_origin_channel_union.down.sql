-- There is no narrower state to return to: the lists in 585 and 667 each drop
-- an origin the other side writes. Keep the union, validated, so a rollback
-- never leaves a constraint that rejects rows either integration created.
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
    CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'mattermost_chat', 'weixin_chat'))
    NOT VALID;
ALTER TABLE issue VALIDATE CONSTRAINT issue_origin_type_check;
