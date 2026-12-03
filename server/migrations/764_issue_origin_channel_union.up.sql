-- issue.origin_type is widened by recreating issue_origin_type_check from a
-- full literal list. The fork (585: mattermost_chat) and upstream
-- (667: weixin_chat) each published such a list without the other's value, so
-- whichever ran last removed the other origin: after 667 every Mattermost
-- `/issue` insert violated the constraint.
--
-- Recreate the CHECK with the union of both lists. NOT VALID keeps the
-- ACCESS EXCLUSIVE lock brief; migration 765 performs the table scan. The
-- pre-migration hooks for 586 and 668 (cmd/migrate) apply the same list
-- before those VALIDATE steps, so both apply orders reach this state.
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
    CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'mattermost_chat', 'weixin_chat'))
    NOT VALID;
