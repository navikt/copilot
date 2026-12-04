CREATE OR REPLACE VIEW `%s.%s.v_billing_user_monthly` AS
SELECT *, user_id = '' AND sku != 'done' AS is_enterprise_total
FROM {{billing_user_monthly}};
