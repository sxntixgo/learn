-- 0027: feedback goes to a todo list an admin names (Settings, Feedback, List; FEEDBACK_LIST to
-- start). Verbatim gokit sqlfeedback.AddList("feedback_settings"); empty means the list named
-- Feedback.

ALTER TABLE feedback_settings ADD COLUMN list text NOT NULL DEFAULT '';
