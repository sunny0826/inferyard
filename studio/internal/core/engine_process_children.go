package core

import "os"

var (
	engineProcessTableFunc    = engineProcessTable
	engineProcessParentReader = readEngineProcessParent
)

func (s *Service) confirmEngineParentMember(child, parent engineProcessIdentity) error {
	actualParent, err := engineProcessParentReader(child.PID)
	if err != nil {
		return err
	}
	if actualParent != parent.PID {
		return os.ErrInvalid
	}
	parentSame, err := s.sameEngineProcess(parent)
	if err != nil {
		return err
	}
	if !parentSame {
		return os.ErrInvalid
	}
	same, err := s.sameEngineProcess(child)
	if err != nil {
		return err
	}
	if !same {
		return os.ErrInvalid
	}
	return nil
}
