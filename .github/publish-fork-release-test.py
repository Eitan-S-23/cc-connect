import copy
import hashlib
import importlib.util
import pathlib
import unittest
import urllib.error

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
