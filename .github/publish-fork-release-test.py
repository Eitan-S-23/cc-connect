import copy
import hashlib
import importlib.util
import pathlib
import unittest
import urllib.error
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('publisher', pathlib.Path(__file__).with_name('publish-fork-release.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class FakePublisher(module.Publisher):
    def __init__(self, outcome):
        self.payload = b'original Actions bytes'
        digest = hashlib.sha256(self.payload).hexdigest()
        expected = {str(n): (len(self.payload), digest) for n in range(7)}
        super().__init__('fixture/repo', 'fork-v1', expected, 'fixture-token')
        self.release = {'id': 42, 'tag_name': self.tag, 'prerelease': True, 'draft': True, 'assets': [{'id': n, 'name': str(n), 'state': 'uploaded', 'size': len(self.payload), 'digest': 'sha256:' + digest} for n in range(7)]}
        self.outcome, self.patches = outcome, 0

    def request(self, endpoint, data=None, binary=False):
        if binary:
            return self.payload
        if data is not None:
            self.patches += 1
            if self.outcome == 'lost_success':
                self.release['draft'] = False
                raise urllib.error.HTTPError('https://fixture.invalid', 500, 'uncertain', {}, None)
            if self.outcome == 'persistent_failure':
                raise urllib.error.HTTPError('https://fixture.invalid', 503, 'temporary', {}, None)
            if self.outcome == 'forbidden':
                raise urllib.error.HTTPError('https://fixture.invalid', 403, 'denied', {}, None)
            self.release['draft'] = False
        return copy.deepcopy(self.release)


class PublicationTests(unittest.TestCase):
    def test_draft_found_when_tag_endpoint_returns_404(self):
        publisher = FakePublisher('success')
        missing = urllib.error.HTTPError('https://fixture.invalid', 404, 'not published', {}, None)
        with patch.object(publisher, 'request', side_effect=[missing, [publisher.release], publisher.release]) as request:
            found = publisher.lookup()
        self.assertEqual(found['id'], 42)
        self.assertEqual([call.args[0] for call in request.call_args_list], [
            'releases/tags/fork-v1', 'releases?per_page=100&page=1', 'releases/42'])

    def test_draft_discovery_paginates_and_does_not_match_other_tags(self):
        publisher = FakePublisher('success')
        missing = urllib.error.HTTPError('https://fixture.invalid', 404, 'not published', {}, None)
        unrelated = [{'id': n + 100, 'tag_name': 'other-' + str(n)} for n in range(100)]
        with patch.object(publisher, 'request', side_effect=[missing, unrelated, [publisher.release], publisher.release]) as request:
            self.assertEqual(publisher.lookup()['id'], 42)
        self.assertEqual(request.call_args_list[2].args[0], 'releases?per_page=100&page=2')

    def test_duplicate_drafts_are_never_selected(self):
        publisher = FakePublisher('success')
        missing = urllib.error.HTTPError('https://fixture.invalid', 404, 'not published', {}, None)
        duplicate = {**publisher.release, 'id': 43}
        with patch.object(publisher, 'request', side_effect=[missing, [publisher.release, duplicate]]):
            with self.assertRaisesRegex(RuntimeError, 'Multiple releases'):
                publisher.lookup()
        self.assertEqual(publisher.patches, 0)

    def test_creation_requires_exhausted_listing(self):
        publisher = FakePublisher('success')
        missing = urllib.error.HTTPError('https://fixture.invalid', 404, 'not published', {}, None)
        with patch.object(publisher, 'request', side_effect=[missing, []]):
            self.assertIsNone(publisher.lookup())
        unrelated = [{'id': n + 100, 'tag_name': 'other-' + str(n)} for n in range(100)]
        with patch.object(publisher, 'request', side_effect=[missing] + [unrelated] * 10):
            with self.assertRaisesRegex(RuntimeError, 'absence is not established'):
                publisher.lookup()

    def test_draft_listing_failure_is_not_absence(self):
        publisher = FakePublisher('success')
        missing = urllib.error.HTTPError('https://fixture.invalid', 404, 'not published', {}, None)
        denied = urllib.error.HTTPError('https://fixture.invalid', 403, 'denied', {}, None)
        with patch.object(publisher, 'request', side_effect=[missing, denied]):
            with self.assertRaises(urllib.error.HTTPError):
                publisher.lookup()

    def test_existing_published_release_needs_no_draft_lookup(self):
        publisher = FakePublisher('success')
        publisher.release['draft'] = False
        with patch.object(publisher, 'request', return_value=publisher.release) as request:
            self.assertFalse(publisher.lookup()['draft'])
        self.assertEqual(request.call_count, 1)

    def test_draft_tag_change_is_rejected(self):
        publisher = FakePublisher('success')
        missing = urllib.error.HTTPError('https://fixture.invalid', 404, 'not published', {}, None)
        with patch.object(publisher, 'request', side_effect=[missing, [publisher.release], {**publisher.release, 'tag_name': 'changed'}]):
            with self.assertRaisesRegex(RuntimeError, 'tag changed'):
                publisher.lookup()

    def test_lost_success_checks_same_release_before_retry(self):
        publisher = FakePublisher('lost_success')
        self.assertFalse(publisher.publish_verified(publisher.release, lambda _: None)['draft'])
        self.assertEqual(publisher.patches, 1)

    def test_mismatched_draft_never_publishes_or_replaces(self):
        publisher = FakePublisher('success')
        publisher.release['assets'][0]['digest'] = 'sha256:other'
        with self.assertRaisesRegex(RuntimeError, 'differs'):
            publisher.publish_verified(publisher.release)
        self.assertEqual(publisher.patches, 0)

    def test_published_match_is_not_published_again(self):
        publisher = FakePublisher('success')
        publisher.release['draft'] = False
        publisher.publish_verified(publisher.release)
        self.assertEqual(publisher.patches, 0)

    def test_temporary_failure_is_bounded_and_retains_draft(self):
        publisher = FakePublisher('persistent_failure')
        with self.assertRaisesRegex(RuntimeError, 'three attempts'):
            publisher.publish_verified(publisher.release, lambda _: None)
        self.assertEqual(publisher.patches, 3)
        self.assertTrue(publisher.release['draft'])

    def test_authorization_failure_is_not_retried(self):
        publisher = FakePublisher('forbidden')
        with self.assertRaises(urllib.error.HTTPError):
            publisher.publish_verified(publisher.release)
        self.assertEqual(publisher.patches, 1)


if __name__ == '__main__':
    unittest.main()
