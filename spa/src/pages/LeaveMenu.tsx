import { useNavigate } from 'react-router';
import { useState } from 'react';
import { leaveCourse } from '../lib/api';
import { ErrorText, Icon, Menu, MenuItem } from '../daylight/ui';
import { useToast } from '../components/Toast';
import { useConfirm } from '../components/useConfirm';

/** For a course somebody shared: the way to take it off your list. */
export default function LeaveMenu({ courseSlug, title }: { courseSlug: string; title: string }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [ask, dialog] = useConfirm();
  const [error, setError] = useState<string | null>(null);

  async function leave() {
    setError(null);
    const result = await leaveCourse(courseSlug);
    if (!result.ok) return setError(result.message);
    toast('You left the course');
    await navigate('/');
  }

  return (
    <>
      <Menu
        label="More for this course"
        className="dl-iconbtn on-ground"
        items={
          <MenuItem
            icon="exit"
            danger
            onSelect={() =>
              ask({
                title: 'Leave this course?',
                body: `${title} goes away from your courses. Its owner has to share it again for you to come back.`,
                confirm: 'Leave course',
                onYes: () => void leave(),
              })
            }
          >
            Leave course
          </MenuItem>
        }
      >
        <Icon name="more" />
      </Menu>
      {error ? <ErrorText>{error}</ErrorText> : null}
      {dialog}
    </>
  );
}
