-- Validate the widened CHECK separately from migration 764 so the validation
-- scan does not inherit migration 764's ACCESS EXCLUSIVE lock.
ALTER TABLE issue VALIDATE CONSTRAINT issue_origin_type_check;
