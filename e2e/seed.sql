-- Test fixture only: enable the API and declare one app per auth mode.
UPDATE settings SET api = 1;
UPDATE users SET passChange = 'No' WHERE id = 1;
-- Sample rows would add PTRs outside the test's control.
DELETE FROM ipaddresses;
-- ssl_code (static app code): phpIPAM writes no changelog row, there is no active user.
-- ssl_token (user login): the phpipam-token header maps to a user, so a changelog row is written.
INSERT INTO api (app_id, app_code, app_permissions, app_security) VALUES
  ('e2ecode', 'e2e0code0e2e0code0e2e0code0e2e01', 2, 'ssl_code'),
  ('e2euser', '', 2, 'ssl_token');
