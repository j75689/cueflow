-- priority decides which of several matching runners gets a job: a higher one first, a lower one only while
-- no higher-priority runner that is online, active and has a free slot could take it (or once the job waited
-- store.RunnerPriorityGrace). Equal priorities race as before. A registration carries the priority it gives.
ALTER TABLE runners ADD COLUMN priority INTEGER NOT NULL DEFAULT 0 CHECK (priority BETWEEN -100 AND 100);
ALTER TABLE runner_registrations ADD COLUMN priority INTEGER NOT NULL DEFAULT 0 CHECK (priority BETWEEN -100 AND 100);
